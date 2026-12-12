package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/core/query"
	triagecore "github.com/stainless-code/verdict/internal/core/triage"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/posture"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storelock"
)

const (
	verbName = "lsp"

	statusAddressed     = "addressed"
	statusFalsePositive = "false-positive"

	codeReadOnly     = "read-only-tool"
	codeUnknownSig   = "unknown-sig"
	codeNoVerifyCmd  = "no-verify-cmd"
	codeStoreBusy    = "store-busy"
	codeCanceled     = "canceled"
	codeVerifyFailed = "verify-failed"

	colon = ": "
)

func (s *Server) writable() bool {
	return posture.Rule{ReadOnly: s.cfg.ReadOnly}.LocalWrites()
}

type writeCall struct {
	layer    ReadModel
	rootID   string
	rootPath string
	dir      string
	arg      findingArgument
}

func (s *Server) handleWrite(
	ctx context.Context, msg *rpcMessage, params *executeCommandParams, republish func(*writeCall),
) {
	if !s.mayWrite(msg, params.Command) {
		return
	}
	arg, problem := findingArgumentOf(params)
	if problem != "" {
		s.refuseParams(msg.ID, problem)
		return
	}
	call, ok := s.writeTarget(msg, arg)
	if !ok {
		return
	}
	if params.Command == CommandVerify {
		s.runVerify(ctx, msg, call, republish)
		return
	}
	s.runTriage(ctx, msg, call, params.Command, republish)
}

func (s *Server) mayWrite(msg *rpcMessage, name string) bool {
	if s.writable() {
		return true
	}
	s.refuse(msg.ID, &core.RefusalError{
		Code:    codeReadOnly,
		Message: core.Msgf("lsp: %s writes, and this server runs --read-only", name),
	})
	return false
}

func (s *Server) writeTarget(msg *rpcMessage, arg findingArgument) (*writeCall, bool) {
	s.stateMu.Lock()
	call := &writeCall{layer: s.layer, rootID: arg.Root, arg: arg}
	s.stateMu.Unlock()
	rootPath, dir, err := call.layer.ResolveBundle(arg.Root, arg.Bundle)
	if errors.Is(err, query.ErrNotFound) {
		s.refuseBundle(msg.ID, &listArgument{Root: arg.Root, Bundle: arg.Bundle})
		return nil, false
	}
	if err != nil {
		s.fail(msg.ID, err)
		return nil, false
	}
	call.rootPath, call.dir = rootPath, dir
	return call, true
}

func findingArgumentOf(params *executeCommandParams) (findingArgument, string) {
	var arg findingArgument
	usage := params.Command + ` takes one argument {"root", "bundle", "sig"}`
	if params.Command != CommandVerify {
		usage = params.Command + ` takes one argument {"root", "bundle", "sig", "rationale"}`
	}
	if detail, ok := decodeArgument(params.Arguments, &arg); !ok {
		return arg, usage + detail
	}
	switch {
	case arg.Root == "" || arg.Bundle == "":
		return arg, usage
	case !query.ValidSig(arg.Sig):
		return arg, params.Command + " needs a finding sig of 4 to 40 hex digits, got " + quote(arg.Sig)
	case params.Command == CommandVerify && arg.Rationale != "":
		return arg, usage
	}
	return arg, ""
}

func decodeArgument(arguments []json.RawMessage, into any) (detail string, ok bool) {
	if len(arguments) != 1 {
		return "", false
	}
	dec := json.NewDecoder(bytes.NewReader(arguments[0]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return colon + err.Error(), false
	}
	_, err := dec.Token()
	return "", errors.Is(err, io.EOF)
}

func (s *Server) runtime() *core.Runtime {
	env := maps.Clone(s.cfg.Env)
	if env == nil {
		env = map[string]string{}
	}
	return &core.Runtime{Now: s.cfg.Now, Env: env}
}

func (s *Server) runTriage(
	ctx context.Context, msg *rpcMessage, call *writeCall, name string, republish func(*writeCall),
) {
	status := statusFalsePositive
	if name == CommandAccept {
		status = statusAddressed
	}
	rationale, ok := s.rationaleFor(ctx, msg, call, name)
	if !ok {
		return
	}
	resp, ref := triagecore.Run(ctx, &triagecore.Request{
		Runtime:        s.runtime(),
		Pr:             call.arg.Bundle,
		RepoRoot:       call.rootPath,
		Sig:            call.arg.Sig,
		Status:         status,
		Rationale:      rationale,
		RefuseWithheld: true,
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
	s.showMessage(msgInfo, "verdict: finding "+shortSig(resp.Data.Sig)+" marked "+resp.Data.Status)
	s.writeEnvelope(msg.ID, core.RenderEnvelope(verbName, "", call.arg.Bundle, resp.At, resp.Next,
		resp.Warnings, resp.Data.Wire(), nil))
}

func (s *Server) rationaleFor(ctx context.Context, msg *rpcMessage, call *writeCall, name string) (string, bool) {
	if name != CommandAccept || call.arg.Rationale != "" {
		return call.arg.Rationale, true
	}
	rationale, err := call.layer.AcceptRationale(ctx, call.rootID, call.arg.Bundle, call.arg.Sig)
	switch {
	case err == nil, errors.Is(err, query.ErrNotFound):
		return rationale, true
	case ctx.Err() != nil:
		s.writeError(msg.ID, rpcRequestCancelled, "request canceled", nil)
	default:
		s.fail(msg.ID, err)
	}
	return "", false
}

func (s *Server) runVerify(ctx context.Context, msg *rpcMessage, call *writeCall, republish func(*writeCall)) {
	unlock, ref := lockBundle(ctx, call.dir)
	if ref != nil {
		s.refuse(msg.ID, ref)
		return
	}
	defer unlock()
	found := s.verifiable(ctx, msg, call)
	if found == nil {
		return
	}
	sig := textOf(found.Record, "sig")
	short := shortSig(sig)
	want := &verifycore.ExpectedCheck{Finding: sig}
	if found.Check != nil {
		want.Command = found.Check.Command
		want.Named = found.Check.Named
		s.logf(msgInfo, "verdict: verifying %s in the sandbox: %s", short, plainLine(found.Check.Command))
	}
	req := verifycore.SandboxedRequest(&core.ReadRequest{
		Runtime:  s.runtime(),
		Repo:     readcommon.BundleProject(call.dir),
		Pr:       call.arg.Bundle,
		RepoRoot: call.rootPath,
	}, s.cfg.Environ)
	req.Commander = coreexec.Watchdog{}
	req.Expect = want
	resp, ref := s.verifyService()(ctx, req)
	republish(call)
	switch {
	case ref == nil:
		s.answerVerify(msg, call, short, resp)
	case ctx.Err() != nil:
		s.writeError(msg.ID, rpcRequestCancelled, "request canceled", nil)
	default:
		s.refuse(msg.ID, ref)
	}
}

func (s *Server) verifiable(ctx context.Context, msg *rpcMessage, call *writeCall) *query.Finding {
	found, err := call.layer.Finding(ctx, call.rootID, call.arg.Bundle, call.arg.Sig)
	switch {
	case errors.Is(err, query.ErrNotFound):
		s.refuse(msg.ID, &core.RefusalError{Code: codeUnknownSig, Message: "refusing verify: finding not in store"})
	case err != nil:
		s.fail(msg.ID, err)
	case found.OtherCheck != "":
		s.refuse(msg.ID, &core.RefusalError{
			Code: codeNoVerifyCmd,
			Message: core.Msgf("patch.json's verifyCmd checks finding %s, not %s",
				shortSig(found.OtherCheck), shortSig(textOf(found.Record, "sig"))),
		})
	default:
		return found
	}
	return nil
}

func (s *Server) verifyService() func(context.Context, *verifycore.Request) (*verifycore.Response, *core.RefusalError) {
	if s.cfg.verify != nil {
		return s.cfg.verify
	}
	return verifycore.Run
}

func (s *Server) answerVerify(msg *rpcMessage, call *writeCall, short string, resp *verifycore.Response) {
	kind := msgInfo
	if resp.Data.Status != core.VerifyFreshPass {
		kind = msgWarning
	}
	s.showMessage(kind, "verdict: verify "+short+colon+resp.Data.Status)
	s.writeEnvelope(msg.ID, core.RenderEnvelope(verbName, resp.Repo, call.arg.Bundle, resp.At, resp.Next,
		resp.Warnings, resp.Data.Wire(), nil))
}

func lockBundle(ctx context.Context, dir string) (func(), *core.RefusalError) {
	unlock, err := storelock.AcquireContext(ctx, dir+"/findings.json", storelock.DefaultWait)
	switch {
	case err == nil:
		return unlock, nil
	case ctx.Err() != nil:
		return nil, &core.RefusalError{Code: codeCanceled, Message: "canceled before verify started"}
	case errors.Is(err, storelock.ErrBusy):
		return nil, &core.RefusalError{
			Code:    codeStoreBusy,
			Message: "another write holds the findings store lock (retry in a moment)",
		}
	default:
		return nil, &core.RefusalError{Code: codeVerifyFailed, Message: core.Msgf("could not take the store lock: %v", err)}
	}
}

func (s *Server) moved(session context.Context, call *writeCall) {
	s.composeMu.Lock()
	defer s.composeMu.Unlock()
	ctx, cancel := context.WithTimeout(session, s.lim.refresh)
	defer cancel()
	call.layer.Invalidate()
	s.stateMu.Lock()
	roots := s.rootsSnapshot()
	s.stateMu.Unlock()
	for i := range roots {
		if roots[i].ID == call.rootID {
			s.compose(ctx, &roots[i], false)
		}
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		s.logf(msgWarning, "verdict: diagnostics did not refresh within %s of the write; run %s",
			s.lim.refresh, CommandRefresh)
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.republishAll()
}

func (s *Server) writeEnvelope(id json.RawMessage, envelope *jq.Obj) {
	s.writeResult(id, json.RawMessage(envelope.MarshalCompact()))
}

func (s *Server) fail(id json.RawMessage, err error) {
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		s.refuse(id, ref)
		return
	}
	s.writeError(id, rpcInternalError, err.Error(), nil)
}

// refuse answers a product refusal and shows it, since not every editor shows
// a failed command.
func (s *Server) refuse(id json.RawMessage, ref *core.RefusalError) {
	message := plainLine(strings.Join(strings.Fields(ref.Message), " "))
	hint := core.VerbRefusalHint(verbName, ref)
	coded := ref.Code + colon + message
	text := "verdict: " + coded
	if hint != "" {
		text += " (" + hint + ")"
	}
	for _, warning := range ref.Warnings {
		s.logf(msgWarning, "verdict: %s", plainLine(warning))
	}
	s.showMessage(msgError, text)
	s.writeError(id, rpcRequestFailed, coded, errorData{Code: ref.Code, Message: message, Hint: hint})
}

func (s *Server) showMessage(kind int, text string) {
	s.notify(methodShowMessage, logMessageParams{Type: kind, Message: text})
}
