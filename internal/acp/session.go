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

type unknownSession struct {
	SessionID string `json:"sessionId"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Hint      string `json:"hint"`
}

func sessionRefusal(sessionID, code, message, hint string) unknownSession {
	return unknownSession{SessionID: sessionID, Code: code, Message: message, Hint: hint}
}

type session struct {
	cancel context.CancelFunc
}

func (s *Server) writeRefusal(id json.RawMessage, rpc int, code, message, hint string) {
	s.writeErrorData(id, rpc, code+": "+message, refusalPayload{Code: code, Message: message, Hint: hint})
}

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
