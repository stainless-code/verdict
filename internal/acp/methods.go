package acp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/query"
)

const (
	methodInitialize        = "initialize"
	methodPing              = "ping"
	methodInitializedNotice = "notifications/initialized"
	methodCancelACP         = "$/cancel_request"
	methodCancelMCP         = "notifications/cancelled" //nolint:misspell // MCP spells the method "cancelled"
	methodAuthenticate      = "authenticate"
	methodSessionNew        = "session/new"
	methodSessionPrompt     = "session/prompt"
	methodSessionCancel     = "session/cancel"
	methodSessionUpdate     = "session/update"
	methodBundlesList       = "verdict/bundles/list"
	methodFindingsList      = "verdict/findings/list"
	methodFindingsGet       = "verdict/findings/get"
	methodFindingsCopy      = "verdict/findings/copy"
	jsonNull                = "null"
	notFoundMessage         = "no such bundle in this served root"
	canceledMessage         = "Request cancelled" //nolint:misspell // ACP names the -32800 error "Request cancelled"
)

func negotiationVersion(_ int) int { return latestProtocol }

func (s *Server) handleInitialize(req *rpcRequest) {
	if len(req.ID) == 0 {
		return
	}
	params, ok := decodeInitialize(req.Params)
	if !ok {
		s.writeError(req.ID, codeBadParams, "invalid initialize params: protocolVersion is required")
		return
	}
	s.ready = true
	s.writeResult(req.ID, initializeResult{
		ProtocolVersion: negotiationVersion(params.ProtocolVersion),
		Capabilities:    s.capabilities(),
		AgentInfo:       serverInfo{Name: serverName, Version: s.cfg.Version, Title: serverName},
		ServerInfo:      serverInfo{Name: serverName, Version: s.cfg.Version},
		AuthMethods:     []any{},
	})
}

func (s *Server) capabilities() map[string]any {
	return map[string]any{
		"loadSession": false,
		"promptCapabilities": map[string]any{
			"image":           false,
			"audio":           false,
			"embeddedContext": false,
		},
		"mcpCapabilities": map[string]any{"http": false, "sse": false},
	}
}

type initializeParams struct {
	ProtocolVersion int `json:"protocolVersion"`
}

func decodeInitialize(raw json.RawMessage) (initializeParams, bool) {
	var params initializeParams
	if len(raw) == 0 || string(raw) == jsonNull {
		return params, false
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wire); err != nil {
		return params, false
	}
	versionRaw, ok := wire["protocolVersion"]
	if !ok || len(versionRaw) == 0 || string(versionRaw) == jsonNull {
		return params, false
	}
	var version int
	if err := json.Unmarshal(versionRaw, &version); err != nil {
		return params, false
	}
	if version <= 0 {
		return params, false
	}
	params.ProtocolVersion = version
	return params, true
}

func decodeCancel(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == jsonNull {
		return "", false
	}
	var params struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || len(params.RequestID) == 0 {
		return "", false
	}
	return string(params.RequestID), true
}

func (s *Server) runQuery(ctx context.Context, req *rpcRequest) {
	switch req.Method {
	case methodBundlesList:
		s.handleBundles(ctx, req)
	case methodFindingsList:
		s.handleFindingsList(ctx, req)
	case methodFindingsGet:
		s.handleFindingsGet(ctx, req)
	case methodFindingsCopy:
		s.handleFindingsCopy(ctx, req)
	}
}

func (s *Server) handleBundles(ctx context.Context, req *rpcRequest) {
	pattern, ok := decodePattern(req.Params)
	if !ok {
		s.writeError(req.ID, codeBadParams, "invalid params: verdict/bundles/list accepts an optional string pattern")
		return
	}
	view, err := s.layer.Bundles(ctx, pattern)
	if err != nil {
		s.writeLayerError(ctx, req.ID, err)
		return
	}
	s.writeResult(req.ID, viewResult(view))
}

func (s *Server) handleFindingsList(ctx context.Context, req *rpcRequest) {
	bundle, ok := decodeBundle(req.Params)
	if !ok {
		s.writeError(req.ID, codeBadParams, "invalid params: verdict/findings/list requires a string bundle")
		return
	}
	view, err := s.layer.Detail(ctx, s.rootID, bundle)
	if err != nil {
		s.writeLayerError(ctx, req.ID, err)
		return
	}
	s.writeResult(req.ID, viewResult(view))
}

func (s *Server) handleFindingsGet(ctx context.Context, req *rpcRequest) {
	bundle, sig, ok := decodeBundleSig(req.Params)
	if !ok {
		s.writeError(req.ID, codeBadParams, "invalid params: verdict/findings/get requires string bundle and sig")
		return
	}
	view, err := s.layer.Show(ctx, s.rootID, bundle, sig)
	if err != nil {
		s.writeLayerError(ctx, req.ID, err)
		return
	}
	s.writeResult(req.ID, viewResult(view))
}

func (s *Server) handleFindingsCopy(ctx context.Context, req *rpcRequest) {
	bundle, sig, ok := decodeBundleSig(req.Params)
	if !ok {
		s.writeError(req.ID, codeBadParams, "invalid params: verdict/findings/copy requires string bundle and sig")
		return
	}
	view, err := s.layer.Copy(ctx, s.rootID, bundle, sig)
	if err != nil {
		s.writeLayerError(ctx, req.ID, err)
		return
	}
	s.writeResult(req.ID, viewResult(view))
}

func viewResult(view *query.View) json.RawMessage {
	result := view.Data.Clone()
	result.Set("at", view.At)
	result.Set("repo", view.Repo)
	result.Set("pr", view.Pr)
	result.Set("next", view.Next)
	result.Set("warnings", core.StringValues(view.Warnings))
	return json.RawMessage(result.MarshalCompact())
}

func (s *Server) writeLayerError(ctx context.Context, id json.RawMessage, err error) {
	if ctx.Err() != nil {
		s.writeError(id, codeCanceled, canceledMessage)
		return
	}
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		s.writeErrorData(id, codeBadParams, ref.Code+": "+ref.Message, refusalData(ref))
		return
	}
	if errors.Is(err, query.ErrNotFound) {
		s.writeErrorData(id, codeBadParams, "not-found: "+notFoundMessage,
			map[string]any{"code": "not-found", "message": notFoundMessage})
		return
	}
	s.logf("query: %v", err)
	s.writeError(id, codeInternal, "internal error")
}

type refusalPayload struct {
	Code     string   `json:"code"`
	Message  string   `json:"message"`
	Hint     string   `json:"hint"`
	RetryAt  string   `json:"retry_at,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

func refusalData(ref *core.RefusalError) refusalPayload {
	return refusalPayload{
		Code:     ref.Code,
		Message:  ref.Message,
		Hint:     core.RefusalHint(ref),
		RetryAt:  ref.RetryAt,
		Warnings: ref.Warnings,
	}
}

func decodePattern(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == jsonNull {
		return "", true
	}
	var params struct {
		Pattern string `json:"pattern"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return "", false
	}
	return params.Pattern, true
}

func decodeBundle(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == jsonNull {
		return "", false
	}
	var params struct {
		Bundle string `json:"bundle"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.Bundle == "" {
		return "", false
	}
	return params.Bundle, true
}

func decodeBundleSig(raw json.RawMessage) (bundle, sig string, ok bool) {
	if len(raw) == 0 || string(raw) == jsonNull {
		return "", "", false
	}
	var params struct {
		Bundle string `json:"bundle"`
		Sig    string `json:"sig"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.Bundle == "" || params.Sig == "" {
		return "", "", false
	}
	return params.Bundle, params.Sig, true
}

type initializeResult struct { //nolint:govet // field order mirrors the wire frame
	ProtocolVersion int            `json:"protocolVersion"`
	Capabilities    map[string]any `json:"agentCapabilities"`
	AgentInfo       serverInfo     `json:"agentInfo"`
	ServerInfo      serverInfo     `json:"serverInfo"`
	AuthMethods     []any          `json:"authMethods"`
}

type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Title   string `json:"title,omitempty"`
}
