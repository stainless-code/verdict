package lsp

import (
	"context"
	"errors"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	learncore "github.com/stainless-code/verdict/internal/core/learn"
	"github.com/stainless-code/verdict/internal/core/query"
)

const (
	// codeFindingUnconfirmed refuses a promotion of a finding nobody confirmed.
	codeFindingUnconfirmed = "finding-unconfirmed"
	// defaultRigor mirrors the learn CLI's --rigor default, as `serve` does.
	defaultRigor = "pointed"
)

// promoteArgument is verdict.promote's argument. The rule and its scope are the
// caller's own words: a finding quotes the change under review, so its text
// never becomes a rule by itself.
type promoteArgument struct {
	Root   string `json:"root"`
	Bundle string `json:"bundle"`
	Sig    string `json:"sig"`
	Rule   string `json:"rule"`
	Scope  string `json:"scope"`
	Rigor  string `json:"rigor,omitempty"`
	ID     string `json:"id,omitempty"`
}

// handlePromote appends one knowledge-base rule for a confirmed finding,
// through the learn service `verdict learn` and `serve` call.
func (s *Server) handlePromote(
	ctx context.Context, msg *rpcMessage, params *executeCommandParams, republish func(*writeCall),
) {
	if !s.mayWrite(msg, params.Command) {
		return
	}
	var arg promoteArgument
	usage := params.Command + ` takes one argument {"root", "bundle", "sig", "rule", "scope", "rigor", "id"}`
	detail, ok := decodeArgument(params.Arguments, &arg)
	if !ok || arg.Root == "" || arg.Bundle == "" || strings.TrimSpace(arg.Rule) == "" ||
		strings.TrimSpace(arg.Scope) == "" {
		s.refuseParams(msg.ID, usage+detail)
		return
	}
	if !query.ValidSig(arg.Sig) {
		s.refuseParams(msg.ID, params.Command+" needs a finding sig of 4 to 40 hex digits, got "+quote(arg.Sig))
		return
	}
	call, ok := s.writeTarget(msg, findingArgument{Root: arg.Root, Bundle: arg.Bundle, Sig: arg.Sig})
	if !ok {
		return
	}
	sig, ok := s.confirmed(ctx, msg, call)
	if !ok {
		return
	}
	s.runPromote(ctx, msg, call, &arg, sig, republish)
}

// confirmed is the full sig of the named finding when it was accepted.
func (s *Server) confirmed(ctx context.Context, msg *rpcMessage, call *writeCall) (string, bool) {
	found, err := call.layer.Finding(ctx, call.rootID, call.arg.Bundle, call.arg.Sig)
	switch {
	case errors.Is(err, query.ErrNotFound):
		s.refuse(msg.ID, &core.RefusalError{Code: codeUnknownSig, Message: "refusing promote: finding not in store"})
	case err != nil:
		s.failRead(ctx, msg.ID, err)
	case textOf(found.Record, "status") != statusAddressed:
		s.refuse(msg.ID, &core.RefusalError{
			Code:    codeFindingUnconfirmed,
			Message: core.Msgf("refusing promote: finding %s is not accepted", shortSig(textOf(found.Record, "sig"))),
		})
	default:
		return textOf(found.Record, "sig"), true
	}
	return "", false
}

func (s *Server) runPromote(
	ctx context.Context, msg *rpcMessage, call *writeCall, arg *promoteArgument, sig string,
	republish func(*writeCall),
) {
	rigor := arg.Rigor
	if rigor == "" {
		rigor = defaultRigor
	}
	resp, ref := learncore.Run(ctx, &learncore.Request{
		Runtime:    s.runtime(),
		RepoRoot:   call.rootPath,
		Rule:       arg.Rule,
		Scope:      arg.Scope,
		Rigor:      rigor,
		ID:         arg.ID,
		Provenance: "verdict finding " + shortSig(sig) + " (" + arg.Bundle + ")",
	})
	switch {
	case ref != nil && ctx.Err() != nil:
		s.writeError(msg.ID, rpcRequestCancelled, "request canceled", nil)
		return
	case ref != nil:
		s.refuse(msg.ID, ref)
		return
	}
	republish(call)
	s.showMessage(msgInfo, "verdict: finding "+shortSig(sig)+" promoted to the knowledge base")
	s.writeEnvelope(msg.ID, core.RenderEnvelope(verbName, "", arg.Bundle, resp.At, resp.Next,
		resp.Warnings, resp.Data.Wire(), nil))
}
