package lsp

import (
	"context"
	"encoding/json"
	"slices"
)

// dismissReasons are the rationales the dismiss actions record. LSP has no
// text prompt, so each reason is its own action; verdict.dismiss takes any
// other.
func dismissReasons() []string {
	return []string{
		"The quoted code does not behave as the finding describes.",
		"The case the finding raises is already handled elsewhere.",
		"The flagged behavior is intended, so this is not a defect.",
	}
}

// handleCodeAction offers, for each finding on the requested lines, to accept
// it, to dismiss it as a false positive, and, when the bundle holds a check for
// it, to verify it. Each action only names a command: nothing is written until
// the client runs it. dispatchRequest refuses a read-only session first.
func (s *Server) handleCodeAction(ctx context.Context, msg *rpcMessage) {
	var params codeActionParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		s.writeError(msg.ID, rpcInvalidParams, "invalid codeAction params: "+err.Error(), nil)
		return
	}
	actions := []codeAction{}
	only := params.Context.Only
	if len(only) > 0 && !slices.Contains(only, kindQuickFix) && !slices.Contains(only, "") {
		s.writeResult(msg.ID, actions)
		return
	}
	asked := params.Range
	shown, left := s.findingsAt(ctx, params.TextDocument.URI, func(r lspRange) bool {
		return r.Start.Line <= lastLine(asked) && asked.Start.Line <= lastLine(r)
	})
	if ctx.Err() != nil {
		s.writeError(msg.ID, rpcRequestCancelled, "request canceled", nil)
		return
	}
	for i := range shown {
		actions = append(actions, findingActions(&shown[i])...)
	}
	actions = append(actions, s.workspaceActions(params.TextDocument.URI, shown)...)
	if left > 0 {
		s.logf(msgInfo, "verdict: code actions cover %d findings on these lines; %d more are left out",
			len(shown), left)
	}
	s.writeResult(msg.ID, answerFor(s.clientReads(), actions))
}

// answerFor is the actions as the client reads them: without literal support,
// each action's command, under the action's title.
func answerFor(client clientSupport, actions []codeAction) any {
	if client.literals {
		return actions
	}
	out := make([]command, 0, len(actions))
	for i := range actions {
		out = append(out, actions[i].Command)
	}
	return out
}

func findingActions(shown *shownFinding) []codeAction {
	data := shown.diag.Data
	short := shortSig(data.Sig)
	action := func(title, name, rationale string) codeAction {
		return codeAction{
			Title:       title,
			Kind:        kindQuickFix,
			Diagnostics: []Diagnostic{shown.diag},
			Command: command{Title: title, Command: name, Arguments: []actionArgument{{
				Root: data.Root, Bundle: data.Bundle, Sig: data.Sig, Rationale: rationale,
			}}},
		}
	}
	out := []codeAction{action("verdict: accept "+short+" (mark addressed)", CommandAccept, "")}
	for _, reason := range dismissReasons() {
		out = append(out, action("verdict: dismiss "+short+" as false positive: "+reason, CommandDismiss, reason))
	}
	if shown.finding.Check != nil {
		out = append(out, action("verdict: verify "+short+" in the sandbox", CommandVerify, ""))
	}
	return out
}

// workspaceActions are the quick fixes that are not about one finding.
func (s *Server) workspaceActions(uri string, shown []shownFinding) []codeAction {
	var out []codeAction
	if s.clientReads().appliesPatches() {
		out = s.patchActions(shown)
	}
	if action, ok := s.packAction(uri); ok {
		out = append(out, action)
	}
	return out
}
