package acp

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// maxSessions caps the in-memory sessions one process hosts. A session is
	// a few words of state and there is no session/close, so the cap is what
	// keeps a looping client from growing the map without bound.
	maxSessions   = 32
	sessionPrefix = "sess_"
	typeText      = "text"
	stopEndTurn   = "end_turn"
	stopCancelled = "cancelled" //nolint:misspell // the ACP stopReason spells it "cancelled"
	// codeLimit is verdict's own session-limit code. ACP reserves -32768 to
	// -32000 and -32899 to -32800 for JSON-RPC and the protocol itself, and asks
	// implementation-specific errors to sit outside both, so this one does.
	codeLimit = -31000
	// codeNotFound is ACP's "Resource not found", the answer for a session the
	// connection does not have (its data carries the requested sessionId).
	codeNotFound = -32002

	refBadParams   = "bad-params"
	refUnknownSess = "unknown-session"
	refBadCwd      = "bad-cwd"
	refLimit       = "session-limit"
	refActive      = "prompt-active"
	refNoAuth      = "no-auth-methods"
)

// unknownSession is the data of a -32002 answer: the requested id the spec
// asks for, beside the same code, message, and hint every refusal carries.
type unknownSession struct {
	SessionID string `json:"sessionId"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Hint      string `json:"hint"`
}

// sessionRefusal builds the -32002 data: the same code, message, and hint a
// refusal carries, with the requested sessionId beside them.
func sessionRefusal(sessionID, code, message, hint string) unknownSession {
	return unknownSession{SessionID: sessionID, Code: code, Message: message, Hint: hint}
}

// session is one in-memory chat. It keeps no history: the only state is the
// cancel hook of the prompt turn that is running, guarded by Server.callMu.
type session struct {
	cancel context.CancelFunc
}

// writeRefusal answers one request with an error whose data carries the same
// code, message, and hint shape the extension methods' refusals do.
func (s *Server) writeRefusal(id json.RawMessage, rpc int, code, message, hint string) {
	s.writeErrorData(id, rpc, code+": "+message, refusalPayload{Code: code, Message: message, Hint: hint})
}

// handleAuthenticate answers the baseline method truthfully: initialize
// advertises no auth methods, so no methodId can name one.
func (s *Server) handleAuthenticate(req *rpcRequest) {
	if len(req.ID) == 0 {
		return
	}
	s.writeRefusal(req.ID, codeBadParams, refNoAuth,
		"authMethods is empty, so there is nothing to authenticate against",
		"try: skip authenticate and call session/new")
}

// handleSessionNew creates one session served from the agent's --root, then
// advertises the slash commands. The response goes first: a client only learns
// the session id from it, so an update that preceded it would be dropped.
// mcpServers is validated and ignored: mcpCapabilities are false and there is
// no model that could call a tool.
func (s *Server) handleSessionNew(req *rpcRequest) {
	if len(req.ID) == 0 {
		return
	}
	cwd, ok := decodeNewSession(req.Params)
	if !ok {
		s.writeRefusal(req.ID, codeBadParams, refBadParams,
			"session/new requires an absolute string cwd and an mcpServers array",
			"try: send {cwd: <absolute path>, mcpServers: []}")
		return
	}
	if msg := s.cwdRefusal(cwd); msg != "" {
		s.writeRefusal(req.ID, codeBadParams, refBadCwd, msg,
			"try: open the checkout this verdict acp serves, or start it with --root <that checkout>")
		return
	}
	id, ok := s.addSession()
	if !ok {
		s.writeRefusal(req.ID, codeLimit, refLimit,
			"too many sessions in this process (the cap is "+strconv.Itoa(maxSessions)+")",
			"try: restart verdict acp, or reuse an open session")
		return
	}
	s.writeResult(req.ID, map[string]string{"sessionId": id})
	s.notify(id, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": availableCommands()})
}

func decodeNewSession(raw json.RawMessage) (string, bool) {
	var params struct {
		Cwd        string          `json:"cwd"`
		MCPServers json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.Cwd == "" {
		return "", false
	}
	servers := strings.TrimSpace(string(params.MCPServers))
	return params.Cwd, servers == "" || servers == jsonNull || strings.HasPrefix(servers, "[")
}

// cwdRefusal is empty when cwd may open a session: --root stays authoritative,
// so cwd must be absolute and be the served root or sit inside it, compared
// after symlinks resolve. A cwd outside the root is refused the way a
// traversal bundle is: before anything reads there. It fails closed: a path
// that cannot be resolved (it does not exist, or a link on the way points
// nowhere) is never judged by its spelling, because a lexical check would let
// root/link/missing through when link leaves the root.
func (s *Server) cwdRefusal(cwd string) string {
	if !filepath.IsAbs(cwd) {
		return "cwd must be an absolute path"
	}
	root, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		return "the served root " + s.root + " cannot be resolved"
	}
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "cwd does not exist or cannot be resolved inside the served root " + s.root
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "cwd is outside the served root " + s.root
	}
	return ""
}

// addSession registers one session, or reports that the cap is reached.
func (s *Server) addSession() (string, bool) {
	s.callMu.Lock()
	defer s.callMu.Unlock()
	if s.stopping || len(s.sessions) >= maxSessions {
		return "", false
	}
	id := sessionPrefix + rand.Text()
	s.sessions[id] = &session{}
	return id, true
}

// notify sends one session/update notification.
func (s *Server) notify(sessionID string, update map[string]any) {
	s.writeFrame(rpcNotification{
		JSONRPC: jsonRPCVersion,
		Method:  methodSessionUpdate,
		Params:  map[string]any{"sessionId": sessionID, "update": update},
	})
}

type promptBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// decodePrompt reads the session/prompt params: sessionId and the prompt
// content-block array are both required. It returns the first non-blank text
// block, the one a slash command arrives in; other block types are ignored.
func decodePrompt(raw json.RawMessage) (sessionID, text string, ok bool) {
	var params struct {
		Prompt    *[]promptBlock `json:"prompt"`
		SessionID string         `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.SessionID == "" || params.Prompt == nil {
		return "", "", false
	}
	for _, block := range *params.Prompt {
		if block.Type == typeText && strings.TrimSpace(block.Text) != "" {
			return params.SessionID, block.Text, true
		}
	}
	return params.SessionID, "", true
}

// handlePrompt admits one prompt turn on the read loop, so the turn is
// registered before the next frame is read: a session/cancel can never
// overtake the prompt it names.
func (s *Server) handlePrompt(ctx context.Context, req *rpcRequest) {
	if len(req.ID) == 0 {
		return
	}
	sessionID, text, ok := decodePrompt(req.Params)
	if !ok {
		s.writeRefusal(req.ID, codeBadParams, refBadParams,
			"session/prompt requires a string sessionId and a prompt array of content blocks",
			`try: send {sessionId, prompt: [{"type": "text", "text": "/bundles"}]}`)
		return
	}
	switch s.admitTurn(ctx, req, sessionID, text) {
	case refUnknownSess:
		const message = "no such session in this process"
		s.writeErrorData(req.ID, codeNotFound, refUnknownSess+": "+message, sessionRefusal(sessionID, refUnknownSess, message,
			"try: call session/new first and use the sessionId it returns"))
	case refActive:
		s.writeRefusal(req.ID, codeInvalidReq, refActive, "this session already has a prompt running",
			"try: wait for its response, or send session/cancel")
	}
}

// admitTurn registers and starts one turn under callMu, the lock Serve takes
// to stop admitting before it waits, and returns the refusal code that kept
// it out (empty when the turn started or the server is stopping).
func (s *Server) admitTurn(ctx context.Context, req *rpcRequest, sessionID, text string) string {
	s.callMu.Lock()
	defer s.callMu.Unlock()
	sess, found := s.sessions[sessionID]
	switch {
	case s.stopping:
		return ""
	case !found:
		return refUnknownSess
	case sess.cancel != nil:
		return refActive
	}
	turn, cancel := context.WithCancel(ctx)
	key := string(req.ID)
	sess.cancel = cancel
	s.calls[key] = cancel
	s.inflight.Go(func() { s.runPrompt(turn, req.ID, sessionID, sess, text) })
	return ""
}

// runPrompt answers one turn: stream the answer as agent_message_chunk
// updates, then reply. A cancel before the reply, from session/cancel or
// $/cancel_request, ends the turn with [stopCancelled], never an error.
// The turn is released before the reply is written, so a client that sends
// its next prompt the moment it reads the reply never meets a busy session.
func (s *Server) runPrompt(ctx context.Context, id json.RawMessage, sessionID string, sess *session, text string) {
	chunks, err := s.compose(ctx, text)
	if err == nil {
		for _, chunk := range chunks {
			if ctx.Err() != nil {
				break
			}
			s.notify(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]string{"type": typeText, "text": chunk},
			})
		}
	}
	canceled := ctx.Err() != nil
	s.endTurn(string(id), sess)
	switch {
	case canceled:
		s.writeResult(id, map[string]string{"stopReason": stopCancelled})
	case err != nil:
		s.logf("prompt: %v", err)
		s.writeError(id, codeInternal, "internal error")
	default:
		s.writeResult(id, map[string]string{"stopReason": stopEndTurn})
	}
}

func (s *Server) endTurn(key string, sess *session) {
	s.callMu.Lock()
	cancel := sess.cancel
	sess.cancel = nil
	delete(s.calls, key)
	s.callMu.Unlock()
	cancel()
}

// handleSessionCancel is the session/cancel notification: it cancels the
// named session's running turn, and does nothing for an idle or unknown one.
func (s *Server) handleSessionCancel(req *rpcRequest) {
	var params struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return
	}
	s.callMu.Lock()
	var cancel context.CancelFunc
	if sess := s.sessions[params.SessionID]; sess != nil {
		cancel = sess.cancel
	}
	s.callMu.Unlock()
	if cancel != nil {
		cancel()
	}
}
