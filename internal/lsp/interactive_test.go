package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/query"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/storelock"
	"github.com/stainless-code/verdict/internal/testenv"
)

const (
	gradedTree = "1111111111111111111111111111111111111111"
	otherTree  = "2222222222222222222222222222222222222222"
	// richBody carries a command link and a remote image a hover must not
	// turn into either.
	richBody = `The loop drops the last row.\nSee [the docs](command:evil) and ![p](http://x/y.png).`
	richKB   = `{"id":"KB-OTHER","rule":"unrelated","scope":"**"}` + "\n" +
		`{"id":"KB-LOOP-01","rule":"count every row","scope":"**"}` + "\n"
)

// richRoot is fixtureRoot's layout with one finding that carries every field a
// hover shows: lens, rule, KB-IDs, and an evidence quote holding a fence.
func richRoot(t *testing.T) string {
	t.Helper()
	root := checkout(t)
	rich := strings.TrimSuffix(findingJSON(sigCrit, "open", "critical", "notes.txt", 2), "}")
	rich = strings.Replace(rich, "Finding c1111111 body with enough substance.", richBody, 1)
	rich += `,"lens":"correctness","tool":"semgrep","rule_id":"go.loop.off-by-one",` +
		`"kb":["KB-LOOP-01","PACK-2"],"quote":"\tfor i := 0; i < n-1; i++ {\u202e\u200b\n` + "```" + `",` +
		`"verification":{"quote":"verified","panel":[]}}`
	writeBundle(t, root, "local-1", rich, findingJSON(sigImp, "open", "important", "other.go", 4))
	writeFile(t, root, ".verdict/state/local-1/source.json",
		`{"schema_version":"1","kind":"range","repo":"acme/app","slug":"1","head_ref":"v2",`+
			`"base_sha":"`+headB+`","head_sha":"`+headB+`","dirty":false,"content_tree":"`+gradedTree+`"}`)
	writeFile(t, root, ".verdict/kb.jsonl", richKB)
	return root
}

// writePatch writes patch.json naming sig's check.
func writePatch(t *testing.T, root, sig, command, extra string) {
	t.Helper()
	writeFile(t, root, ".verdict/state/local-1/patch.json",
		`{"findingSig":"`+sig+`","verifyCmd":"`+command+`"`+extra+`}`)
}

// finishOK ends a session that shuts down cleanly.
func finishOK(t *testing.T, s *session, id int) {
	t.Helper()
	if err := s.finish(id); err != nil {
		t.Fatal(err)
	}
}

// wantText fails unless got is want.
func wantText(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s =\n%q\nwant\n%q", what, got, want)
	}
}

// wantStored fails unless the store holds sig at status with rationale.
func wantStored(t *testing.T, root, sig, status, rationale string) {
	t.Helper()
	gotStatus, gotWhy := storedFindingFields(t, root, sig)
	wantText(t, "stored "+shortSig(sig), gotStatus+" / "+gotWhy, status+" / "+rationale)
}

// ready starts a session over root with notes.txt open and published.
func ready(t *testing.T, cfg *Config, root string) *session {
	t.Helper()
	s := startSession(t, cfg)
	s.initialize(1, nil)
	s.notify(methodInitialized, map[string]any{})
	openDoc(s, fileURI(root, "notes.txt"), 1, notesText)
	s.barrier(2, 0)
	return s
}

func hoverAt(t *testing.T, s *session, id int, uri string, line, character int) wireFrame {
	t.Helper()
	s.request(id, methodHover, map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     map[string]any{"line": line, "character": character},
	})
	_, resp := s.awaitResponse(id)
	return resp
}

func hoverText(t *testing.T, f *wireFrame) string {
	t.Helper()
	var result hoverResult
	if err := json.Unmarshal(f.Result, &result); err != nil || result.Contents.Kind != "markdown" {
		t.Fatalf("hover answered %s", f.raw)
	}
	return result.Contents.Value
}

func execute(s *session, id int, command string, arguments ...any) ([]wireFrame, wireFrame) {
	s.t.Helper()
	s.request(id, methodExecuteCommand, map[string]any{"command": command, "arguments": arguments})
	return s.awaitResponse(id)
}

func target(root, sig string) map[string]any {
	return map[string]any{"root": query.RootID(root), "bundle": "local-1", "sig": sig}
}

// shownMessages returns the window/showMessage texts among frames.
func shownMessages(t *testing.T, frames []wireFrame) string {
	t.Helper()
	var out []string
	for i := range frames {
		if frames[i].Method != methodShowMessage {
			continue
		}
		var p logMessageParams
		if err := json.Unmarshal(frames[i].Params, &p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p.Message)
	}
	return strings.Join(out, "\n")
}

func readStore(t *testing.T, root string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, ".verdict", "state", "local-1", "findings.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// storedFindingFields reads one stored record's status and rationale.
func storedFindingFields(t *testing.T, root, sig string) (string, string) {
	t.Helper()
	var entries []struct {
		Sig       string `json:"sig"`
		Status    string `json:"status"`
		Rationale string `json:"rationale"`
	}
	if err := json.Unmarshal([]byte(readStore(t, root)), &entries); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Sig == sig {
			return e.Status, e.Rationale
		}
	}
	t.Fatalf("no finding %s", sig)
	return "", ""
}

// refusedWith fails unless f is a RequestFailed carrying code.
func refusedWith(t *testing.T, what string, f *wireFrame, code string) {
	t.Helper()
	wantError(t, what, f, rpcRequestFailed)
	if !strings.Contains(f.raw, `"data":{"code":"`+code+`"`) {
		t.Fatalf("%s answered %s, want code %s", what, f.raw, code)
	}
}

// TestHoverShowsTheStoredFinding pins the hover over a finding: severity,
// rigor, status, the body neutralized, the quote in a fence it cannot close,
// lens, rule, KB-IDs linked to their rows, and the proof status.
func TestHoverShowsTheStoredFinding(t *testing.T) {
	t.Parallel()
	root := richRoot(t)
	writePatch(t, root, sigCrit, "go test ./...", "")
	s := ready(t, newConfig(root), root)
	resp := hoverAt(t, s, 3, fileURI(root, "notes.txt"), 1, 4)
	want := "**critical** · rigor `walked` · `open`\n\n" +
		"The loop drops the last row.\n\n" +
		"See [the docs]\u200b(command:evil) and !\u200b[p]\u200b(http://x/y.png).\n\n" +
		"Evidence (quote verified):\n\n" +
		"````\n\tfor i := 0; i < n-1; i++ {\n```\n````\n\n" +
		"- Lens: `correctness`\n" +
		"- Rule: `semgrep` `go.loop.off-by-one`\n" +
		"- KB: [`KB-LOOP-01`](" + fileURI(root, ".verdict/kb.jsonl") + "#L2), `PACK-2`\n" +
		"- Proof: not run · `go test ./...`\n" +
		"- Finding `c1111111` in `local-1`"
	if got := hoverText(t, &resp); got != want {
		t.Fatalf("hover =\n%q\nwant\n%q", got, want)
	}
	if !strings.Contains(string(resp.Result), `"range":{"start":{"line":1,"character":0},"end":{"line":1,"character":8}}`) {
		t.Errorf("hover range = %s, want the diagnostic's", resp.Result)
	}
	for i, at := range [][2]int{{0, 0}, {2, 0}} {
		if got := hoverAt(t, s, 4+i, fileURI(root, "notes.txt"), at[0], at[1]); string(got.Result) != "null" {
			t.Errorf("hover at %v = %s, want null", at, got.raw)
		}
	}
	// A file that is not open publishes whole-line ranges, which end at the
	// next line's start without covering it.
	other := hoverAt(t, s, 6, fileURI(root, "other.go"), 3, 40)
	if got := hoverText(t, &other); !strings.HasPrefix(got, "**important**") {
		t.Errorf("hover on a closed file = %q", got)
	}
	if got := hoverAt(t, s, 7, fileURI(root, "other.go"), 4, 0); string(got.Result) != "null" {
		t.Errorf("hover on the line after = %s, want null", got.raw)
	}
	finishOK(t, s, 9)
}

// TestHoverSaysAStaleProofIsStale pins the proof line against report's own
// verdict: a pass recorded on other content reads stale, and a patch that
// names another finding is not this one's proof.
func TestHoverSaysAStaleProofIsStale(t *testing.T) {
	t.Parallel()
	root := richRoot(t)
	writePatch(t, root, sigCrit, "go test ./...", `,"verifyExit":0`)
	writeFile(t, root, ".verdict/state/local-1/"+verifycore.ReceiptFile,
		`{"schema_version":"2","command":"go test ./...","sig":"`+sigCrit+`","tree":"`+otherTree+`",`+
			`"at":"2026-11-02T11:00:00Z","exit":0,"timed_out":false}`)
	s := ready(t, newConfig(root), root)
	resp := hoverAt(t, s, 3, fileURI(root, "notes.txt"), 1, 0)
	if got := hoverText(t, &resp); !strings.Contains(got, "\n- Proof: `stale` · `go test ./...`\n") {
		t.Errorf("hover proof = %q, want stale", got)
	}
	writePatch(t, root, sigImp, "go test ./...", "")
	resp = hoverAt(t, s, 4, fileURI(root, "notes.txt"), 1, 0)
	if got := hoverText(t, &resp); !strings.Contains(got, "\n- Proof: no check for this finding\n") {
		t.Errorf("hover proof = %q, want none for another finding's check", got)
	}
	finishOK(t, s, 5)
}

// TestHoverLinksNoRuleOutsideTheRoot proves a knowledge base that resolves
// outside the served root places no link.
func TestHoverLinksNoRuleOutsideTheRoot(t *testing.T) {
	t.Parallel()
	root := richRoot(t)
	outside := filepath.Join(t.TempDir(), "kb.jsonl")
	if err := os.WriteFile(outside, []byte(richKB), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, ".verdict", "kb.jsonl")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	s := ready(t, newConfig(root), root)
	resp := hoverAt(t, s, 3, fileURI(root, "notes.txt"), 1, 0)
	if got := hoverText(t, &resp); !strings.Contains(got, "\n- KB: `KB-LOOP-01`, `PACK-2`\n") {
		t.Errorf("hover KB = %q, want ids with no link", got)
	}
	finishOK(t, s, 4)
}

func codeActions(t *testing.T, s *session, id int, uri string, line int, only []string) []codeAction {
	t.Helper()
	at := map[string]any{"line": line, "character": 0}
	asked := map[string]any{"diagnostics": []any{}}
	if only != nil {
		asked["only"] = only
	}
	s.request(id, methodCodeAction, map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range":        map[string]any{"start": at, "end": at},
		"context":      asked,
	})
	_, resp := s.awaitResponse(id)
	var out []codeAction
	if err := json.Unmarshal(resp.Result, &out); err != nil || out == nil {
		t.Fatalf("codeAction answered %s", resp.raw)
	}
	return out
}

func actionLines(actions []codeAction) string {
	lines := make([]string, 0, len(actions))
	for i := range actions {
		a := &actions[i]
		lines = append(lines, a.Kind+" "+a.Command.Command+" "+a.Title+" / "+a.Command.Arguments[0].Rationale)
	}
	return strings.Join(lines, "\n")
}

// TestCodeActionsOfferEachWrite pins the actions on a finding's line: accept,
// one dismissal per reason, and verify only when the bundle holds a check for
// that finding. Each names a command and the finding, and writes nothing.
func TestCodeActionsOfferEachWrite(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	s := ready(t, newConfig(root), root)
	uri := fileURI(root, "notes.txt")
	before := readStore(t, root)
	const triage = "quickfix verdict.accept verdict: accept c1111111 (mark addressed) / \n" +
		"quickfix verdict.dismiss verdict: dismiss c1111111 as false positive: The quoted code does not behave " +
		"as the finding describes. / The quoted code does not behave as the finding describes.\n" +
		"quickfix verdict.dismiss verdict: dismiss c1111111 as false positive: The case the finding raises is " +
		"already handled elsewhere. / The case the finding raises is already handled elsewhere.\n" +
		"quickfix verdict.dismiss verdict: dismiss c1111111 as false positive: The flagged behavior is " +
		"intended, so this is not a defect. / The flagged behavior is intended, so this is not a defect."
	wantText(t, "actions", actionLines(codeActions(t, s, 3, uri, 1, nil)), triage)
	writePatch(t, root, sigCrit, "go test ./...", "")
	actions := codeActions(t, s, 4, uri, 1, []string{"quickfix"})
	wantText(t, "actions with a check", actionLines(actions),
		triage+"\nquickfix verdict.verify verdict: verify c1111111 in the sandbox / ")
	for i := range actions {
		arg := actions[i].Command.Arguments[0]
		if arg.Root != query.RootID(root) || arg.Bundle != "local-1" || arg.Sig != sigCrit ||
			len(actions[i].Diagnostics) != 1 || actions[i].Diagnostics[0].Code != sigCrit {
			t.Errorf("action %d names %+v", i, arg)
		}
	}
	if got := codeActions(t, s, 5, uri, 2, nil); len(got) != 0 {
		t.Errorf("a line with no finding offers %s", actionLines(got))
	}
	if got := codeActions(t, s, 6, uri, 1, []string{"refactor"}); len(got) != 0 {
		t.Errorf("a refactor-only request offers %s", actionLines(got))
	}
	if readStore(t, root) != before {
		t.Error("offering actions changed the findings store")
	}
	finishOK(t, s, 7)
}

// noVerify fails the test if the verify service is reached.
func noVerify(t *testing.T) func(context.Context, *verifycore.Request) (*verifycore.Response, *core.RefusalError) {
	t.Helper()
	return func(context.Context, *verifycore.Request) (*verifycore.Response, *core.RefusalError) {
		t.Error("the verify service ran")
		return nil, &core.RefusalError{Code: "verify-failed", Message: "unreachable"}
	}
}

// TestReadOnlyOffersAndRunsNoWrite proves --read-only: no code action is
// advertised or answered, every write command refuses read-only-tool, the
// store keeps its bytes, and hover still answers.
func TestReadOnlyOffersAndRunsNoWrite(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	writePatch(t, root, sigCrit, "go test ./...", "")
	cfg := newConfig(root)
	cfg.ReadOnly = true
	cfg.verify = noVerify(t)
	s := ready(t, cfg, root)
	uri := fileURI(root, "notes.txt")
	before := readStore(t, root)
	s.request(3, methodCodeAction, map[string]any{"textDocument": map[string]any{"uri": uri}})
	_, resp := s.awaitResponse(3)
	wantError(t, "codeAction under --read-only", &resp, rpcMethodNotFound)
	for i, name := range []string{CommandAccept, CommandDismiss, CommandVerify} {
		arg := target(root, sigCrit)
		if name == CommandDismiss {
			arg["rationale"] = "The quoted code does not behave as the finding describes."
		}
		frames, got := execute(s, 4+i, name, arg)
		refusedWith(t, name, &got, "read-only-tool")
		want := "verdict: read-only-tool: lsp: " + name + " writes, and this server runs --read-only " +
			"(try: restart verdict lsp without --read-only)"
		if !strings.HasSuffix(shownMessages(t, frames), want) {
			t.Errorf("%s showed %q, want %q", name, shownMessages(t, frames), want)
		}
	}
	if readStore(t, root) != before {
		t.Error("a refused write changed the findings store")
	}
	if got := hoverAt(t, s, 7, uri, 1, 0); !strings.Contains(string(got.Result), "markdown") {
		t.Errorf("hover under --read-only = %s", got.raw)
	}
	finishOK(t, s, 8)
}

// TestAcceptAndDismissTriageAndRepublish pins the two triage commands: the
// status and rationale the store records, the envelope answered, the message
// shown, and the diagnostic cleared before the answer.
func TestAcceptAndDismissTriageAndRepublish(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	s := ready(t, newConfig(root), root)

	mark := len(s.snapshot())
	frames, resp := execute(s, 3, CommandAccept, target(root, sigCrit))
	wantResult := `{"schema_version":"1","verb":"lsp","repo":"","pr":null,"at":"2026-11-02T12:00:00Z",` +
		`"next":"none — triage recorded","warnings":[],"data":{"sig":"` + sigCrit + `","status":"addressed"},"error":null}`
	wantText(t, "accept", string(resp.Result), wantResult)
	wantStored(t, root, sigCrit, "addressed", "Finding c1111111 body with enough substance.")
	cleared := summarize(publishes(t, frames[mark:]))
	if want := fileURI(root, "notes.txt") + " v1 "; !strings.Contains(cleared, want) {
		t.Errorf("publishes before the answer = %q, want %q cleared", cleared, want)
	}
	wantText(t, "shown", shownMessages(t, frames[mark:]), "verdict: finding c1111111 marked addressed")

	other := target(root, sigImp)
	other["rationale"] = "The flagged behavior is intended, so this is not a defect."
	_, resp = execute(s, 4, CommandDismiss, other)
	if resp.Error != nil {
		t.Fatalf("dismiss = %s", resp.raw)
	}
	wantStored(t, root, sigImp, "false-positive", "The flagged behavior is intended, so this is not a defect.")
	finishOK(t, s, 5)
}

// TestWriteCommandsRefuseWithoutWriting pins every refusal a write command
// makes before the store changes.
func TestWriteCommandsRefuseWithoutWriting(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	writePatch(t, root, sigImp, "go test ./...", "")
	cfg := newConfig(root)
	cfg.verify = noVerify(t)
	s := ready(t, cfg, root)
	before := readStore(t, root)
	with := func(key string, value any) map[string]any {
		arg := target(root, sigCrit)
		arg[key] = value
		return arg
	}
	id := 2
	for name, tc := range map[string]struct {
		argument any
		command  string
		code     string
	}{
		"dismiss with no reason":      {command: CommandDismiss, argument: target(root, sigCrit), code: "rationale-required"},
		"dismiss with a short reason": {command: CommandDismiss, argument: with("rationale", "no"), code: "rationale-required"},
		"unknown finding":             {command: CommandAccept, argument: with("sig", "abcdef"), code: "unknown-sig"},
		"unknown bundle":              {command: CommandAccept, argument: with("bundle", "local-9"), code: "missing-bundle"},
		"unknown root":                {command: CommandAccept, argument: with("root", "elsewhere"), code: "missing-bundle"},
		"verify an unknown finding":   {command: CommandVerify, argument: with("sig", "abcdef"), code: "unknown-sig"},
		"verify another's check":      {command: CommandVerify, argument: target(root, sigCrit), code: "no-verify-cmd"},
	} {
		id++
		_, got := execute(s, id, tc.command, tc.argument)
		refusedWith(t, name, &got, tc.code)
	}
	for name, tc := range map[string]struct {
		command   string
		arguments []any
	}{
		"no argument":           {command: CommandAccept},
		"two arguments":         {command: CommandAccept, arguments: []any{target(root, sigCrit), target(root, sigImp)}},
		"an unknown member":     {command: CommandDismiss, arguments: []any{with("rationle", "x")}},
		"a sig that is no hex":  {command: CommandAccept, arguments: []any{with("sig", "../x")}},
		"no bundle":             {command: CommandAccept, arguments: []any{with("bundle", "")}},
		"verify with rationale": {command: CommandVerify, arguments: []any{with("rationale", "x")}},
	} {
		id++
		_, got := execute(s, id, tc.command, tc.arguments...)
		wantError(t, name, &got, rpcInvalidParams)
		if !strings.Contains(got.raw, `"data":{"code":"bad-params"`) {
			t.Errorf("%s answered %s", name, got.raw)
		}
	}
	if readStore(t, root) != before {
		t.Error("a refused write changed the findings store")
	}
	finishOK(t, s, id+1)
}

// TestVerifyRunsAsVerifySandbox pins what the editor asks of the verify
// service: the bundle's own check, sandboxed, with serve's timeout, no extra
// environment, and never the network-only opt-in.
func TestVerifyRunsAsVerifySandbox(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	writePatch(t, root, sigCrit, "go test ./...", "")
	asked := make(chan verifycore.Request, 1)
	cfg := newConfig(root)
	cfg.Environ = []string{"PATH=/bin"}
	cfg.verify = func(_ context.Context, req *verifycore.Request) (*verifycore.Response, *core.RefusalError) {
		asked <- *req
		return &verifycore.Response{
			At: "2026-11-02T12:00:00Z", Next: "record",
			Data: &core.VerifyData{Exit: 1, Status: core.VerifyFail, Sandboxed: true},
		}, nil
	}
	s := ready(t, cfg, root)
	frames, resp := execute(s, 3, CommandVerify, target(root, sigCrit))
	if !strings.Contains(string(resp.Result), `"verb":"lsp"`) || !strings.Contains(string(resp.Result), `"status":"fail"`) {
		t.Fatalf("verify = %s", resp.raw)
	}
	wantText(t, "shown", shownMessages(t, frames), "verdict: verify c1111111: fail")
	req := <-asked
	wantSandboxedOnly(t, &req)
	if req.Expect == nil || *req.Expect != (verifycore.ExpectedCheck{Finding: sigCrit, Command: "go test ./...", Named: true}) {
		t.Errorf("expected check = %+v", req.Expect)
	}
	wantText(t, "request target", strings.Join([]string{req.Repo, req.Pr, req.RepoRoot, strings.Join(req.Environ, " ")}, " | "),
		strings.Join([]string{"acme/app", "local-1", root, "PATH=/bin"}, " | "))
	finishOK(t, s, 4)
}

// wantSandboxedOnly fails on any posture broader than `verify --sandbox` with
// serve's timeout and the bundle's own check.
func wantSandboxedOnly(t *testing.T, req *verifycore.Request) {
	t.Helper()
	if !req.Sandbox || req.SandboxNetworkOnly || req.TimeoutRaw != "300" || req.EnvAllowlist != nil ||
		req.Command != "" || req.Group != "" || req.Rerun || req.Commander == nil {
		t.Errorf("request = %+v", req)
	}
}

// TestVerifyPassesTheServiceRefusalThrough proves the real service decides: a
// bundle with no patch refuses as `verify` does.
func TestVerifyPassesTheServiceRefusalThrough(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	s := ready(t, newConfig(root), root)
	_, resp := execute(s, 3, CommandVerify, target(root, sigCrit))
	refusedWith(t, "verify with no patch.json", &resp, "missing-patch")
	finishOK(t, s, 4)
}

// wantBlockedWrite fails unless the check ran as far as its write and the
// write failed: touch names the path it could not create.
func wantBlockedWrite(t *testing.T, resp *wireFrame) {
	t.Helper()
	var attempt struct {
		Data core.VerifyData `json:"data"`
	}
	if err := json.Unmarshal(resp.Result, &attempt); err != nil {
		t.Fatalf("verify = %s: %v", resp.raw, err)
	}
	tail := attempt.Data.OutputTail
	for _, want := range []string{"attempting-escape", "touch: ", "escaped"} {
		if !strings.Contains(tail, want) {
			t.Errorf("a write outside the sandbox printed %q, want %q", tail, want)
		}
	}
	wantText(t, "a write outside the sandbox", attempt.Data.Status, core.VerifyFail)
}

// TestVerifyUnderTheRealSandbox runs a check end to end: it runs sandboxed,
// cannot write outside, and the hover then reports what the receipt is worth.
func TestVerifyUnderTheRealSandbox(t *testing.T) {
	t.Parallel()
	root := richRoot(t)
	escaped := filepath.ToSlash(filepath.Join(t.TempDir(), "escaped"))
	writePatch(t, root, sigCrit, "true", "")
	cfg := newConfig(root)
	cfg.Environ = append(testenv.Base(nil), "HOME="+t.TempDir())
	s := ready(t, cfg, root)
	frames, resp := execute(s, 3, CommandVerify, target(root, sigCrit))
	if resp.Error != nil && strings.Contains(resp.raw, `"code":"sandbox-unavailable"`) {
		t.Skipf("no enforced sandbox here: %s", resp.Error.Message)
	}
	if !strings.Contains(string(resp.Result), `"sandboxed":true`) ||
		!strings.Contains(string(resp.Result), `"status":"fresh-pass"`) {
		t.Fatalf("verify = %s (%s)", resp.raw, shownMessages(t, frames))
	}
	// The fixture's graded tree is not the tree the check ran on.
	hover := hoverAt(t, s, 4, fileURI(root, "notes.txt"), 1, 0)
	if got := hoverText(t, &hover); !strings.Contains(got, "\n- Proof: `stale` · `true`\n") {
		t.Errorf("hover after verify = %q", got)
	}
	// The service's static refusals hold: an absolute path outside /tmp, which
	// the gate leaves for scratch, never runs.
	writePatch(t, root, sigCrit, "touch /var/verdict-escaped", "")
	_, resp = execute(s, 5, CommandVerify, target(root, sigCrit))
	refusedWith(t, "an escaping verifyCmd", &resp, "verify-repo-escape")
	// What the static check cannot see, the sandbox stops. The script is
	// staged, so the snapshot holds it, and it says it ran before it writes.
	writeFile(t, root, "escape.sh", "echo attempting-escape >&2\ntouch '"+escaped+"'\n")
	gitAdd(t, root, "escape.sh")
	writePatch(t, root, sigCrit, "bash ./escape.sh", "")
	_, resp = execute(s, 6, CommandVerify, target(root, sigCrit))
	wantBlockedWrite(t, &resp)
	if _, err := os.Stat(escaped); err == nil {
		t.Error("the check wrote outside the sandbox")
	}
	finishOK(t, s, 7)
}

// TestVerifyWaitsOnTheStoreLock proves verify serializes with every other
// writer of the bundle.
func TestVerifyWaitsOnTheStoreLock(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	writePatch(t, root, sigCrit, "go test ./...", "")
	cfg := newConfig(root)
	cfg.verify = noVerify(t)
	s := ready(t, cfg, root)
	unlock, err := storelock.Acquire(filepath.Join(root, ".verdict", "state", "local-1")+"/findings.json",
		storelock.DefaultWait)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	_, resp := execute(s, 3, CommandVerify, target(root, sigCrit))
	refusedWith(t, "verify on a held lock", &resp, "store-busy")
	finishOK(t, s, 4)
}

// TestCancelStopsAVerify proves $/cancelRequest reaches the running check.
func TestCancelStopsAVerify(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	writePatch(t, root, sigCrit, "go test ./...", "")
	entered := make(chan struct{})
	cfg := newConfig(root)
	cfg.verify = func(ctx context.Context, _ *verifycore.Request) (*verifycore.Response, *core.RefusalError) {
		close(entered)
		<-ctx.Done()
		return nil, &core.RefusalError{Code: "verify-failed", Message: "canceled"}
	}
	s := ready(t, cfg, root)
	s.request(3, methodExecuteCommand, map[string]any{"command": CommandVerify, "arguments": []any{target(root, sigCrit)}})
	testenv.Until(t, func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	})
	s.notify(methodCancel, map[string]any{"id": 3})
	_, resp := s.awaitResponse(3)
	wantError(t, "a canceled verify", &resp, rpcRequestCancelled)
	finishOK(t, s, 4)
}

// TestOneLineIsBoundedAndSaysSo proves a line carrying more findings than one
// request renders says how many it left out, in the hover and in the log.
func TestOneLineIsBoundedAndSaysSo(t *testing.T) {
	t.Parallel()
	root := checkout(t)
	var findings []string
	for i := range 10 {
		sig := strings.Repeat(strconv.Itoa(i), 40)
		findings = append(findings, findingJSON(sig, "open", "important", "notes.txt", 2))
	}
	writeBundle(t, root, "local-1", findings...)
	s := ready(t, newConfig(root), root)
	resp := hoverAt(t, s, 3, fileURI(root, "notes.txt"), 1, 0)
	got := hoverText(t, &resp)
	if n := strings.Count(got, "- Finding `"); n != 8 || !strings.HasSuffix(got, "\n\n---\n\nFindings here not shown: 2.") {
		t.Errorf("hover shows %d findings and ends %q", n, got[max(len(got)-60, 0):])
	}
	mark := len(s.snapshot())
	if actions := codeActions(t, s, 4, fileURI(root, "notes.txt"), 1, nil); len(actions) != 8*4 {
		t.Errorf("code actions = %d, want 4 for each of 8 findings", len(actions))
	}
	want := "verdict: code actions cover 8 findings on these lines; 2 more are left out"
	if got := logs(t, s.snapshot()[mark:]); !slices.Contains(got, want) {
		t.Errorf("logs = %q, want %q", got, want)
	}
	finishOK(t, s, 5)
}

// TestAWithheldFindingIsNeitherShownNorWritten proves a finding the policy
// withheld stays unpublished and unwritable, by sig too, as on `serve`.
func TestAWithheldFindingIsNeitherShownNorWritten(t *testing.T) {
	t.Parallel()
	root := checkout(t)
	held := strings.TrimSuffix(findingJSON(sigCrit, "open", "critical", "notes.txt", 2), "}") +
		`,"withheld":{"source":"agent","reason":"outside the change under review","at":"2026-11-01T00:00:00Z"}}`
	writeBundle(t, root, "local-1", held)
	writePatch(t, root, sigCrit, "go test ./...", "")
	cfg := newConfig(root)
	cfg.verify = noVerify(t)
	s := ready(t, cfg, root)
	before := readStore(t, root)
	if got := hoverAt(t, s, 3, fileURI(root, "notes.txt"), 1, 0); string(got.Result) != "null" {
		t.Errorf("hover on a withheld finding = %s", got.raw)
	}
	for i, name := range []string{CommandAccept, CommandDismiss, CommandVerify} {
		arg := target(root, sigCrit)
		if name == CommandDismiss {
			arg["rationale"] = "The quoted code does not behave as the finding describes."
		}
		_, got := execute(s, 4+i, name, arg)
		refusedWith(t, name+" on a withheld finding", &got, "unknown-sig")
	}
	if readStore(t, root) != before {
		t.Error("a withheld finding was written")
	}
	finishOK(t, s, 7)
}
