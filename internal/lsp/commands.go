package lsp

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

// codeBadParams is the registered refusal for executeCommand params this
// server cannot act on: an unknown command or malformed arguments.
const codeBadParams = "bad-params"

// handleExecuteCommand runs one command. An unknown name refuses with the
// advertised set. republish is what a command that wrote calls.
func (s *Server) handleExecuteCommand(ctx context.Context, msg *rpcMessage, republish func(*writeCall)) {
	var params executeCommandParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		s.refuseParams(msg.ID, "workspace/executeCommand params are not an object: "+err.Error())
		return
	}
	switch params.Command {
	case CommandRefresh:
		s.handleRefresh(ctx, msg)
	case CommandBundles:
		s.handleBundles(ctx, msg, &params)
	case CommandFindings:
		s.handleFindings(ctx, msg, &params)
	case CommandThreads:
		s.handleThreads(ctx, msg, &params)
	case CommandAccept, CommandDismiss, CommandVerify:
		s.handleWrite(ctx, msg, &params, republish)
	case CommandPromote:
		s.handlePromote(ctx, msg, &params, republish)
	case CommandPatch:
		s.handlePatch(ctx, msg, &params)
	case CommandApplyPatch:
		s.handleApplyPatch(ctx, msg, &params)
	case CommandPackTest:
		s.handlePackTest(ctx, msg, &params)
	default:
		advertised := capabilities(false, s.writable(), s.clientReads()).ExecuteCommandProvider.Commands
		s.refuseParams(msg.ID, "unknown command "+quote(params.Command)+
			"; this server advertises "+strings.Join(advertised, ", "))
	}
}

// handleRefresh drops every cached view, reselects and recomposes every
// root, and republishes. It is the escape hatch for a filesystem whose
// mtimes the watcher cannot see.
func (s *Server) handleRefresh(ctx context.Context, msg *rpcMessage) {
	s.composeMu.Lock()
	defer s.composeMu.Unlock()
	s.stateMu.Lock()
	s.layer.Invalidate()
	roots := s.rootsSnapshot()
	s.stateMu.Unlock()
	for i := range roots {
		s.compose(ctx, &roots[i], true)
		if ctx.Err() != nil {
			s.writeError(msg.ID, rpcRequestCancelled, "request canceled", nil)
			return
		}
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	result := refreshResult{At: core.NowUTC(s.cfg.Now()), Roots: []refreshRow{}}
	for i := range roots {
		row := refreshRow{Root: roots[i].ID}
		if state := s.states[roots[i].ID]; state != nil {
			row.Bundle, row.Findings, row.Truncated = state.bundle, len(state.items), state.truncated
		}
		result.Roots = append(result.Roots, row)
	}
	result.Published = s.republishAll()
	s.writeResult(msg.ID, result)
}

// refuseParams answers InvalidParams with the registered refusal code and
// its hint.
func (s *Server) refuseParams(id json.RawMessage, message string) {
	s.writeError(id, rpcInvalidParams, codeBadParams+": "+message, errorData{
		Code:    codeBadParams,
		Message: message,
		Hint:    core.HintFor(codeBadParams),
	})
}

func quote(s string) string {
	raw, err := jq.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(raw)
}
