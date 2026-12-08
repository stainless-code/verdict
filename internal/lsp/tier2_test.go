package lsp

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	fixcore "github.com/stainless-code/verdict/internal/core/fix"
	"github.com/stainless-code/verdict/internal/core/query"
	"github.com/stainless-code/verdict/internal/testenv"
)

const fixedText = "top\nbetter line\nbottom\n"

// editor is the capabilities of a client that applies workspace edits.
func editor() map[string]any {
	caps := literalClient()
	caps["workspace"] = map[string]any{"applyEdit": true, "workspaceEdit": map[string]any{
		"documentChanges": true, "resourceOperations": []string{"create", "rename", "delete"},
	}}
	return caps
}

// patchRoot is fixtureRoot with a fix.patch that rewrites notes.txt line 2,
// made by git from the file's current content.
func patchRoot(t *testing.T) string {
	t.Helper()
	root := fixtureRoot(t)
	writeFile(t, root, "notes.txt", notesText)
	gitAdd(t, root, "notes.txt")
	writeFile(t, root, "notes.txt", fixedText)
	cmd := exec.CommandContext(t.Context(), "git", "diff", "--no-color", "--full-index", "--no-renames",
		"--src-prefix=a/", "--dst-prefix=b/", "--", "notes.txt")
	cmd.Dir, cmd.Env, cmd.WaitDelay = root, testenv.Base(nil), time.Minute
	patch, err := cmd.Output()
	if err != nil {
		t.Fatalf("git diff: %v", err)
	}
	writeFile(t, root, ".verdict/state/local-1/fix.patch", string(patch))
	writeFile(t, root, "notes.txt", notesText)
	return root
}

// edits starts a session over root as an editor that applies edits, with
// notes.txt open.
func edits(t *testing.T, cfg *Config, root string, capabilities map[string]any) *session {
	t.Helper()
	s := startSession(t, cfg)
	s.initializeAs(1, capabilities, nil)
	s.notify(methodInitialized, map[string]any{})
	openDoc(s, fileURI(root, "notes.txt"), 1, notesText)
	s.barrier(2, 0)
	return s
}

func bundleArg(root string) map[string]any {
	return map[string]any{"root": query.RootID(root), "bundle": "local-1"}
}

func resultData(t *testing.T, f *wireFrame) string {
	t.Helper()
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(f.Result, &envelope); err != nil || len(envelope.Data) == 0 {
		t.Fatalf("answered %s", f.raw)
	}
	return string(envelope.Data)
}

func patchHash(t *testing.T, f *wireFrame) string {
	t.Helper()
	var data struct {
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal([]byte(resultData(t, f)), &data); err != nil || len(data.SHA256) != 64 {
		t.Fatalf("no patch hash in %s", f.raw)
	}
	return data.SHA256
}

// asked waits for the server's own request and returns its frame.
func asked(t *testing.T, s *session) wireFrame {
	t.Helper()
	var found wireFrame
	testenv.Until(t, func() bool {
		for _, f := range s.snapshot() {
			if f.Method == methodApplyEdit {
				found = f
				return true
			}
		}
		return false
	})
	return found
}

func askedNothing(t *testing.T, frames []wireFrame) {
	t.Helper()
	for i := range frames {
		if frames[i].Method == methodApplyEdit {
			t.Errorf("a refused apply still sent %s", frames[i].raw)
		}
	}
}

func readFile(t *testing.T, root, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestPatchPreviewAndApply pins the whole round: the preview's texts, the one
// versioned edit sent to the editor, and the answer once the editor takes it.
// The server itself writes no file.
func TestPatchPreviewAndApply(t *testing.T) {
	t.Parallel()
	root := patchRoot(t)
	s := edits(t, newConfig(root), root, editor())
	uri := fileURI(root, "notes.txt")
	_, preview := execute(s, 3, CommandPatch, bundleArg(root))
	hash := patchHash(t, &preview)
	row := `{"path":"notes.txt","uri":"` + uri + `","op":"modify","state":`
	wantText(t, "preview", resultData(t, &preview),
		`{"root":"`+query.RootID(root)+`","bundle":"local-1","sha256":"`+hash+`","ready":true,"patch":[`+row+
			`"ready","before":"top\nnew line\nbottom\n","after":"top\nbetter line\nbottom\n"}]}`)
	arg := bundleArg(root)
	arg["sha256"] = hash
	s.request(4, methodExecuteCommand, map[string]any{"command": CommandApplyPatch, "arguments": []any{arg}})
	request := asked(t, s)
	wantText(t, "applyEdit", string(request.ID)+" "+string(request.Params),
		`"verdict-1" {"label":"verdict: apply the fix patch","edit":{"documentChanges":[{"textDocument":`+
			`{"version":1,"uri":"`+uri+`"},"edits":[{"newText":"top\nbetter line\nbottom\n","range":`+
			`{"start":{"line":0,"character":0},"end":{"line":3,"character":0}}}]}]}}`)
	s.sendRaw(`{"jsonrpc":"2.0","id":"verdict-1","result":{"applied":true}}`)
	frames, resp := s.awaitResponse(4)
	wantText(t, "applied", resultData(t, &resp),
		`{"root":"`+query.RootID(root)+`","bundle":"local-1","sha256":"`+hash+`","patch":[`+row+`"applied"}]}`)
	if !strings.Contains(shownMessages(t, frames), "verdict: applied the fix patch to 1 file; review and save") {
		t.Errorf("shown %q", shownMessages(t, frames))
	}
	if got := readFile(t, root, "notes.txt"); got != notesText {
		t.Errorf("the server wrote notes.txt: %q", got)
	}
	finishOK(t, s, 5)
}

// TestApplyCreatesAndDeletesThroughResourceOperations pins the edit for a
// patch that adds one file and removes another, neither open.
func TestApplyCreatesAndDeletesThroughResourceOperations(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	writeFile(t, root, "gone.txt", "bye\n")
	gitAdd(t, root, "gone.txt")
	const patch = "diff --git a/gone.txt b/gone.txt\ndeleted file mode 100644\n" +
		"index b023018cabc396e7692c70bbf5784a93d3f738ab..0000000000000000000000000000000000000000\n" +
		"--- a/gone.txt\n+++ /dev/null\n@@ -1 +0,0 @@\n-bye\n" +
		"diff --git a/new.txt b/new.txt\nnew file mode 100644\n" +
		"index 0000000000000000000000000000000000000000..ce013625030ba8dba906f756967f9e9ca394464a\n" +
		"--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1 @@\n+hello\n"
	writeFile(t, root, ".verdict/state/local-1/fix.patch", patch)
	s := edits(t, newConfig(root), root, editor())
	s.request(3, methodExecuteCommand,
		map[string]any{"command": CommandApplyPatch, "arguments": []any{bundleArg(root)}})
	request := asked(t, s)
	wantText(t, "applyEdit", string(request.Params),
		`{"label":"verdict: apply the fix patch","edit":{"documentChanges":[`+
			`{"kind":"delete","uri":"`+fileURI(root, "gone.txt")+`"},`+
			`{"options":{"overwrite":false,"ignoreIfExists":false},"kind":"create","uri":"`+
			fileURI(root, "new.txt")+`"},`+
			`{"textDocument":{"version":null,"uri":"`+fileURI(root, "new.txt")+`"},"edits":[{"newText":"hello\n",`+
			`"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":0}}}]}]}}`)
	s.sendRaw(`{"jsonrpc":"2.0","id":"verdict-1","result":{"applied":true}}`)
	s.awaitResponse(3)
	finishOK(t, s, 4)

	// Each operation needs its own capability: either one missing refuses.
	for _, ops := range [][]string{nil, {"create"}, {"delete"}} {
		limited := editor()
		limited["workspace"] = map[string]any{"applyEdit": true, "workspaceEdit": map[string]any{
			"documentChanges": true, "resourceOperations": ops,
		}}
		s = edits(t, newConfig(root), root, limited)
		frames, got := execute(s, 3, CommandApplyPatch, bundleArg(root))
		wantError(t, "apply without resource operations", &got, rpcInvalidParams)
		if !strings.Contains(got.raw, "cannot create or delete files") {
			t.Errorf("%v: answered %s", ops, got.raw)
		}
		askedNothing(t, frames)
		finishOK(t, s, 4)
	}
}

// TestApplyNeedsVersionedEdits pins who may apply: only a version on the edit
// stops it landing on text typed after the check, so a client without
// workspace/applyEdit or documentChanges gets the preview and nothing else.
func TestApplyNeedsVersionedEdits(t *testing.T) {
	t.Parallel()
	for name, workspace := range map[string]map[string]any{
		"no documentChanges": {"applyEdit": true},
		"no applyEdit":       {"workspaceEdit": map[string]any{"documentChanges": true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			previewsOnly(t, workspace)
		})
	}
}

func previewsOnly(t *testing.T, workspace map[string]any) {
	t.Helper()
	root := patchRoot(t)
	caps := literalClient()
	caps["workspace"] = workspace
	s := startSession(t, newConfig(root))
	initialized := s.initializeAs(1, caps, nil)
	if strings.Contains(initialized.raw, `"`+CommandApplyPatch+`"`) ||
		!strings.Contains(initialized.raw, `"`+CommandPatch+`"`) {
		t.Errorf("advertised %s", initialized.raw)
	}
	s.notify(methodInitialized, map[string]any{})
	openDoc(s, fileURI(root, "notes.txt"), 1, notesText)
	s.barrier(2, 0)
	_, preview := execute(s, 3, CommandPatch, bundleArg(root))
	patchHash(t, &preview)
	frames, got := execute(s, 4, CommandApplyPatch, bundleArg(root))
	wantError(t, "apply", &got, rpcInvalidParams)
	askedNothing(t, frames)
	for _, a := range codeActions(t, s, 5, fileURI(root, "notes.txt"), 1, nil) {
		if a.Command.Command == CommandApplyPatch {
			t.Errorf("offered %q", a.Title)
		}
	}
	finishOK(t, s, 6)
}

// movedBase is one way the base under a previewed patch can have moved.
type movedBase struct {
	move func(t *testing.T, root string, s *session)
	sha  string
	want string
	// hint is the advice a client shows; empty means the restore line.
	hint string
}

// TestApplyRefusesWhatMoved proves each way the base can have moved refuses
// patch-stale and sends the editor nothing.
func TestApplyRefusesWhatMoved(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]movedBase{
		"changed on disk": {
			move: func(t *testing.T, root string, _ *session) {
				t.Helper()
				writeFile(t, root, "notes.txt", "other\n")
			},
			want: "notes.txt changed since the patch was made",
		},
		"already applied": {
			move: func(t *testing.T, root string, s *session) {
				t.Helper()
				writeFile(t, root, "notes.txt", fixedText)
				s.notify(methodDidClose, map[string]any{"textDocument": map[string]any{
					"uri": fileURI(root, "notes.txt"),
				}})
			},
			want: "notes.txt already holds the patched content",
			hint: "try: nothing to apply: every file in fix.patch already holds the patched content",
		},
		"unsaved edits": {
			move: func(_ *testing.T, root string, s *session) {
				s.notify(methodDidChange, map[string]any{
					"textDocument":   map[string]any{"uri": fileURI(root, "notes.txt"), "version": 2},
					"contentChanges": []any{map[string]any{"text": "typed\n"}},
				})
			},
			want: "notes.txt has unsaved changes in the editor",
		},
		"another patch than previewed": {
			sha:  strings.Repeat("0", 64),
			want: "fix.patch changed since it was previewed",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			refusesMoved(t, tc)
		})
	}
}

func refusesMoved(t *testing.T, tc movedBase) {
	t.Helper()
	root := patchRoot(t)
	s := edits(t, newConfig(root), root, editor())
	if tc.move != nil {
		tc.move(t, root, s)
	}
	arg := bundleArg(root)
	if tc.sha != "" {
		arg["sha256"] = tc.sha
	}
	frames, got := execute(s, 3, CommandApplyPatch, arg)
	refusedWith(t, "apply", &got, "patch-stale")
	if !strings.Contains(got.raw, tc.want) {
		t.Errorf("answered %s, want %q", got.raw, tc.want)
	}
	hint := tc.hint
	if hint == "" {
		hint = "try: save or restore the named files to the patch's base, or run verdict fix again " +
			"for a patch of the current tree"
	}
	if !strings.Contains(got.raw, `"hint":"`+hint+`"`) {
		t.Errorf("answered %s, want hint %q", got.raw, hint)
	}
	askedNothing(t, frames)
	finishOK(t, s, 4)
}

// awaitAsked waits for the server's own request under id.
func awaitAsked(t *testing.T, s *session, id string) {
	t.Helper()
	testenv.Until(t, func() bool {
		return slices.ContainsFunc(s.snapshot(), func(f wireFrame) bool { return string(f.ID) == id })
	})
}

// TestApplyReportsAnEditorThatDidNotTakeTheEdit covers the client's refusal,
// its error answer, and a cancel while the editor has not answered.
func TestApplyReportsAnEditorThatDidNotTakeTheEdit(t *testing.T) {
	t.Parallel()
	root := patchRoot(t)
	s := edits(t, newConfig(root), root, editor())
	apply := map[string]any{"command": CommandApplyPatch, "arguments": []any{bundleArg(root)}}
	for i, reply := range []string{
		`"result":{"applied":false,"failureReason":"the document moved"}`,
		`"error":{"code":-32603,"message":"the document moved"}`,
	} {
		id := 3 + i
		s.request(id, methodExecuteCommand, apply)
		askedID := `"verdict-` + []string{"1", "2"}[i] + `"`
		awaitAsked(t, s, askedID)
		s.sendRaw(`{"jsonrpc":"2.0","id":` + askedID + `,` + reply + `}`)
		_, got := s.awaitResponse(id)
		refusedWith(t, "apply", &got, "patch-stale")
		if !strings.Contains(got.raw, "the editor did not apply the patch (the document moved)") {
			t.Errorf("answered %s", got.raw)
		}
	}
	s.request(5, methodExecuteCommand, apply)
	awaitAsked(t, s, `"verdict-3"`)
	s.notify(methodCancel, map[string]any{"id": 5})
	_, got := s.awaitResponse(5)
	wantError(t, "canceled apply", &got, rpcRequestCancelled)
	// A late answer to a request nobody waits for is dropped, not refused.
	mark := len(s.snapshot())
	s.sendRaw(`{"jsonrpc":"2.0","id":"verdict-3","result":{"applied":true}}`)
	if frames := s.barrier(6, mark); len(frames) != 0 {
		t.Errorf("a late reply was answered with %s", frames[0].raw)
	}
	finishOK(t, s, 7)
}

// TestPatchPostureAndCapabilities pins who may preview and apply: --read-only
// previews and refuses the apply, and a client that cannot apply edits is
// offered neither the command nor the action.
func TestPatchPostureAndCapabilities(t *testing.T) {
	t.Parallel()
	root := patchRoot(t)
	cfg := newConfig(root)
	cfg.ReadOnly = true
	s := edits(t, cfg, root, editor())
	_, preview := execute(s, 3, CommandPatch, bundleArg(root))
	patchHash(t, &preview)
	frames, got := execute(s, 4, CommandApplyPatch, bundleArg(root))
	refusedWith(t, "apply under --read-only", &got, "read-only-tool")
	askedNothing(t, frames)
	finishOK(t, s, 5)

	s = edits(t, newConfig(root), root, literalClient())
	frames, got = execute(s, 3, CommandApplyPatch, bundleArg(root))
	wantError(t, "apply without applyEdit", &got, rpcInvalidParams)
	askedNothing(t, frames)
	for _, a := range codeActions(t, s, 4, fileURI(root, "notes.txt"), 1, nil) {
		if a.Command.Command == CommandApplyPatch {
			t.Errorf("offered %q to a client that cannot apply edits", a.Title)
		}
	}
	finishOK(t, s, 5)

	s = edits(t, newConfig(root), root, editor())
	actions := codeActions(t, s, 3, fileURI(root, "notes.txt"), 1, nil)
	last := actions[len(actions)-1]
	wantText(t, "apply action", last.Command.Command+" "+last.Title+" "+last.Command.Arguments[0].Bundle+
		" "+last.Command.Arguments[0].Sig, "verdict.applyPatch verdict: apply the fix patch (1 file) local-1 ")
	finishOK(t, s, 4)
}

// TestPatchRefusals pins the argument, bundle, and patch refusals of both
// commands.
func TestPatchRefusals(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	s := edits(t, newConfig(root), root, editor())
	_, got := execute(s, 3, CommandPatch, bundleArg(root))
	refusedWith(t, "no patch", &got, "missing-fix-patch")
	arg := bundleArg(root)
	arg["sha256"] = "x"
	_, got = execute(s, 4, CommandPatch, arg)
	wantError(t, "preview with a hash", &got, rpcInvalidParams)
	arg = bundleArg(root)
	arg["bundle"] = "local-9"
	_, got = execute(s, 5, CommandApplyPatch, arg)
	refusedWith(t, "unknown bundle", &got, "missing-bundle")
	writeFile(t, root, ".verdict/state/local-1/fix.patch",
		"diff --git a/../out.txt b/../out.txt\nnew file mode 100644\n"+
			"index 0000000000000000000000000000000000000000..ce013625030ba8dba906f756967f9e9ca394464a\n"+
			"--- /dev/null\n+++ b/../out.txt\n@@ -0,0 +1 @@\n+hello\n")
	frames, got := execute(s, 6, CommandApplyPatch, bundleArg(root))
	refusedWith(t, "escaping patch", &got, "patch-unsafe")
	askedNothing(t, frames)
	finishOK(t, s, 7)
}

// TestACommittedPatchIsRefused proves a fix.patch that arrived with the
// repository is neither previewed nor applied.
func TestACommittedPatchIsRefused(t *testing.T) {
	t.Parallel()
	root := patchRoot(t)
	gitAdd(t, root, ".verdict/state/local-1/fix.patch")
	s := edits(t, newConfig(root), root, editor())
	for i, name := range []string{CommandPatch, CommandApplyPatch} {
		frames, got := execute(s, 3+i, name, bundleArg(root))
		refusedWith(t, name, &got, "patch-unsafe")
		if !strings.Contains(got.raw, "is committed in this repository") {
			t.Errorf("%s answered %s", name, got.raw)
		}
		askedNothing(t, frames)
	}
	finishOK(t, s, 5)
}

func promoteArg(root string) map[string]any {
	arg := target(root, sigCrit)
	arg["rule"], arg["scope"] = "Count every row before returning from a loop.", "notes.txt"
	return arg
}

// TestPromoteWritesOnlyAConfirmedFinding pins promotion: an open finding is
// refused, an accepted one appends the caller's rule with the finding as its
// provenance.
func TestPromoteWritesOnlyAConfirmedFinding(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	s := ready(t, newConfig(root), root)
	kb := filepath.Join(root, ".verdict", "kb.jsonl")
	_, got := execute(s, 3, CommandPromote, promoteArg(root))
	refusedWith(t, "an open finding", &got, "finding-unconfirmed")
	if _, err := os.Stat(kb); err == nil {
		t.Fatal("a refused promotion wrote the knowledge base")
	}
	execute(s, 4, CommandAccept, target(root, sigCrit))
	frames, got := execute(s, 5, CommandPromote, promoteArg(root))
	if got.Error != nil {
		t.Fatalf("promote answered %s", got.raw)
	}
	rows := readFile(t, root, ".verdict/kb.jsonl")
	for _, want := range []string{
		`"rule":"Count every row before returning from a loop."`, `"scope":"notes.txt"`,
		`"provenance":"verdict finding c1111111 (local-1)"`, `"rigor":"pointed"`,
	} {
		if !strings.Contains(rows, want) {
			t.Errorf("kb.jsonl = %s, want %s", rows, want)
		}
	}
	if !strings.Contains(shownMessages(t, frames), "promoted to the knowledge base") {
		t.Errorf("shown %q", shownMessages(t, frames))
	}
	finishOK(t, s, 6)
}

// TestPromoteRefusals pins what promotion never does: write under --read-only,
// make a rule out of a finding's own text, or accept an unknown finding.
func TestPromoteRefusals(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	writeBundle(t, root, "local-1", findingJSON(sigCrit, "addressed", "critical", "notes.txt", 2))
	cfg := newConfig(root)
	cfg.ReadOnly = true
	s := ready(t, cfg, root)
	_, got := execute(s, 3, CommandPromote, promoteArg(root))
	refusedWith(t, "read-only promote", &got, "read-only-tool")
	finishOK(t, s, 4)

	s = ready(t, newConfig(root), root)
	for i, missing := range []string{"rule", "scope"} {
		arg := promoteArg(root)
		arg[missing] = "  "
		_, got = execute(s, 3+i, CommandPromote, arg)
		wantError(t, "promote without "+missing, &got, rpcInvalidParams)
	}
	arg := promoteArg(root)
	arg["sig"] = sigInfo
	_, got = execute(s, 5, CommandPromote, arg)
	refusedWith(t, "unknown finding", &got, "unknown-sig")
	if _, err := os.Stat(filepath.Join(root, ".verdict", "kb.jsonl")); err == nil {
		t.Fatal("a refused promotion wrote the knowledge base")
	}
	finishOK(t, s, 6)
}

// publishedFor is the last diagnostics set published for uri, one line per
// diagnostic.
func publishedFor(t *testing.T, frames []wireFrame, uri string) string {
	t.Helper()
	out := "none"
	for i := range frames {
		if frames[i].Method != methodPublish {
			continue
		}
		var p publishParams
		if err := json.Unmarshal(frames[i].Params, &p); err != nil {
			t.Fatal(err)
		}
		if p.URI != uri {
			continue
		}
		out = diagnosticLines(p.Diagnostics)
	}
	return out
}

func diagnosticLines(diags []Diagnostic) string {
	lines := make([]string, 0, len(diags))
	for i := range diags {
		d := &diags[i]
		lines = append(lines, strings.Join([]string{
			d.Source, d.Code, string(rune('0' + d.Severity)), rangeKey(d.Range), d.Message,
		}, "|"))
	}
	return strings.Join(lines, "\n")
}

const badManifest = `{
  "schema_version": "1",
  "name": "acme/team",
  "version": "1.0.0",
  "flavor": "red",
  "lenses": [
    {"id": "Bad Id"}
  ]
}
`

// TestPackManifestIsValidatedAgainstThePublishedSchema pins the diagnostics of
// an open pack.json, which files count as one, and that closing clears them.
func TestPackManifestIsValidatedAgainstThePublishedSchema(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	s := ready(t, newConfig(root), root)
	uri := fileURI(root, ".verdict/packs/team/pack.json")
	writeFile(t, root, ".verdict/packs/team/pack.json", badManifest)
	openDoc(s, uri, 1, badManifest)
	got := publishedFor(t, s.barrier(3, 0), uri)
	wantText(t, "manifest diagnostics", got,
		"verdict pack|schema|1|4:0-4:18|$: additional properties not allowed: flavor\n"+
			`verdict pack|schema|1|6:0-6:20|$.lenses[0].id: "Bad Id" does not match pattern "^[a-z0-9][a-z0-9-]*$"`)
	mark := len(s.snapshot())
	s.notify(methodDidClose, map[string]any{"textDocument": map[string]any{"uri": uri}})
	wantText(t, "after close", publishedFor(t, s.barrier(4, mark), uri), "")

	other := fileURI(root, "tool/pack.json")
	writeFile(t, root, "tool/pack.json", `{"name":"not a lens pack"}`)
	mark = len(s.snapshot())
	openDoc(s, other, 1, `{"name":"not a lens pack"}`)
	wantText(t, "another tool's pack.json", publishedFor(t, s.barrier(5, mark), other), "none")
	finishOK(t, s, 6)
}

// writeEvalPack writes a pack with one eval case whose expectation is expect.
func writeEvalPack(t *testing.T, root, dir, expect string) {
	t.Helper()
	writeFile(t, root, dir+"/pack.json", `{"schema_version":"1","name":"acme/team","version":"1.0.0",`+
		`"severity":{"s":"important"},"rules":[{"id":"rule-a","severity":"s","globs":["**/*.go"]}]}`)
	writeFile(t, root, dir+"/rules/rule-a.md", "rule body\n")
	writeFile(t, root, dir+"/evals/case/diff.patch",
		"diff --git a/src/a.go b/src/a.go\n--- a/src/a.go\n+++ b/src/a.go\n@@ -1 +1 @@\n-old\n+new\n")
	writeFile(t, root, dir+"/evals/case/findings.json", "[]")
	writeFile(t, root, dir+"/evals/case/expect.json", expect)
}

// TestPackTestPublishesFailures runs a pack's eval cases from the editor,
// under --read-only because it writes nothing: the failure lands on the case
// file, and a later passing run clears it.
func TestPackTestPublishesFailures(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	writeEvalPack(t, root, "packs/team", `{"rules":["missing"]}`)
	cfg := newConfig(root)
	cfg.ReadOnly = true
	s := ready(t, cfg, root)
	manifest := map[string]any{"uri": fileURI(root, "packs/team/pack.json")}
	expect := fileURI(root, "packs/team/evals/case/expect.json")
	frames, got := execute(s, 3, CommandPackTest, manifest)
	wantText(t, "summary", resultData(t, &got), `{"pack":"acme/team","cases":[{"case":"case","status":"FAIL",`+
		`"reason":"unknown rule id missing","file":"evals/case/expect.json"}],`+
		`"summary":{"pass":0,"skip":0,"fail":1}}`)
	wantText(t, "diagnostics", publishedFor(t, frames, expect),
		"verdict pack test|case|1|0:0-1:0|FAIL case: unknown rule id missing")
	writeFile(t, root, "packs/team/evals/case/expect.json", `{"rules":[]}`)
	mark := len(s.snapshot())
	frames, _ = execute(s, 4, CommandPackTest, manifest)
	wantText(t, "after the fix", publishedFor(t, frames[mark:], expect), "")
	finishOK(t, s, 5)
}

// TestPackTestRefusals pins that only a pack.json inside a served root is
// read, and that a loader refusal lands on the manifest.
func TestPackTestRefusals(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	outside := t.TempDir()
	writeEvalPack(t, outside, "team", `{"rules":[]}`)
	if err := os.Symlink(filepath.Join(outside, "team"), filepath.Join(root, "linked")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	writeFile(t, root, "broken/pack.json", `{"schema_version":"1"}`)
	s := ready(t, newConfig(root), root)
	for i, uri := range []string{
		fileURI(outside, "team/pack.json"),
		fileURI(root, "linked/pack.json"),
		fileURI(root, "notes.txt"),
	} {
		_, got := execute(s, 3+i, CommandPackTest, map[string]any{"uri": uri})
		refusedWith(t, uri, &got, "pack-unsafe-path")
	}
	_, got := execute(s, 6, CommandPackTest, map[string]any{"uri": fileURI(root, "absent/pack.json")})
	refusedWith(t, "no manifest", &got, "bad-pack")
	manifest := fileURI(root, "broken/pack.json")
	frames, got := execute(s, 7, CommandPackTest, map[string]any{"uri": manifest})
	refusedWith(t, "broken manifest", &got, "bad-pack")
	if published := publishedFor(t, frames, manifest); !strings.HasPrefix(published, "verdict pack test|bad-pack|1|") {
		t.Errorf("diagnostics = %q", published)
	}
	finishOK(t, s, 8)
}

// plannedCall plans the bundle's patch against the session's open buffers, so
// a test can move one between the plan and the edit.
func plannedCall(t *testing.T, s *session, root string) *patchCall {
	t.Helper()
	served := newServedRoot(root, runtime.GOOS == "windows")
	plan, ref := fixcore.PlanPatch(root, filepath.Join(root, ".verdict", "state", "local-1"),
		func(rel string) []fixcore.Buffer { return s.server.buffersOf(&served, rel) })
	if ref != nil {
		t.Fatal(ref.Message)
	}
	return &patchCall{plan: plan, root: served}
}

func editJSON(t *testing.T, s *session, call *patchCall) string {
	t.Helper()
	edit, problem := s.server.editFor(s.server.clientReads(), call)
	if problem != "" {
		t.Fatal(problem)
	}
	raw, err := json.Marshal(edit)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestEditKeepsTheVersionThePlanChecked proves a buffer that moves between the
// plan and the edit keeps the checked version on the edit, which the editor
// then refuses.
func TestEditKeepsTheVersionThePlanChecked(t *testing.T) {
	t.Parallel()
	root := patchRoot(t)
	s := edits(t, newConfig(root), root, editor())
	uri := fileURI(root, "notes.txt")
	call := plannedCall(t, s, root)
	s.notify(methodDidChange, map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": 2},
		"contentChanges": []any{map[string]any{"text": "top\nOWN\nbottom\n"}},
	})
	s.barrier(3, 0)
	if got := editJSON(t, s, call); !strings.Contains(got, `{"version":1,"uri":"`+uri+`"}`) {
		t.Errorf("edit = %s, want the version the plan checked", got)
	}
	finishOK(t, s, 4)
}

const deletePatch = "diff --git a/gone.txt b/gone.txt\ndeleted file mode 100644\n" +
	"index b023018cabc396e7692c70bbf5784a93d3f738ab..0000000000000000000000000000000000000000\n" +
	"--- a/gone.txt\n+++ /dev/null\n@@ -1 +0,0 @@\n-bye\n"

// TestDeletingAnOpenFileCarriesItsVersion: a delete operation takes no
// version, so an open file's goes ahead of it on an edit that changes nothing.
func TestDeletingAnOpenFileCarriesItsVersion(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	writeFile(t, root, "gone.txt", "bye\n")
	writeFile(t, root, ".verdict/state/local-1/fix.patch", deletePatch)
	s := edits(t, newConfig(root), root, editor())
	uri := fileURI(root, "gone.txt")
	openDoc(s, uri, 7, "bye\n")
	s.barrier(3, 0)
	wantText(t, "edit", editJSON(t, s, plannedCall(t, s, root)),
		`{"documentChanges":[{"textDocument":{"version":7,"uri":"`+uri+`"},"edits":[]},`+
			`{"kind":"delete","uri":"`+uri+`"}]}`)
	finishOK(t, s, 4)
}

// foldsCase reports a filesystem that reads two cases of a name as one file.
func foldsCase(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "probe", "")
	_, err := os.Stat(filepath.Join(dir, "PROBE"))
	return err == nil
}

// TestACaseVariantIsAnotherFile: where case matters, a patch for notes.txt
// neither reads nor edits an open Notes.txt that holds the same text.
func TestACaseVariantIsAnotherFile(t *testing.T) {
	t.Parallel()
	if foldsCase(t) {
		t.Skip("needs a case-sensitive filesystem")
	}
	root := patchRoot(t)
	writeFile(t, root, "Notes.txt", notesText)
	s := startSession(t, newConfig(root))
	s.initializeAs(1, editor(), nil)
	s.notify(methodInitialized, map[string]any{})
	openDoc(s, fileURI(root, "Notes.txt"), 3, notesText)
	s.barrier(2, 0)
	got := editJSON(t, s, plannedCall(t, s, root))
	if !strings.Contains(got, `{"version":null,"uri":"`+fileURI(root, "notes.txt")+`"}`) {
		t.Errorf("edit = %s, want notes.txt and no borrowed version", got)
	}
	finishOK(t, s, 3)
}

// TestACaseVariantOfOneFileIsItsDocument: where case folds, the same two
// spellings are one file, so the open one takes the edit and its unsaved text
// refuses it.
func TestACaseVariantOfOneFileIsItsDocument(t *testing.T) {
	t.Parallel()
	if !foldsCase(t) {
		t.Skip("needs a case-insensitive filesystem")
	}
	root := patchRoot(t)
	uri := fileURI(root, "Notes.txt")
	s := startSession(t, newConfig(root))
	s.initializeAs(1, editor(), nil)
	s.notify(methodInitialized, map[string]any{})
	openDoc(s, uri, 3, notesText)
	s.barrier(2, 0)
	if got := editJSON(t, s, plannedCall(t, s, root)); !strings.Contains(got, `{"version":3,"uri":"`+uri+`"}`) {
		t.Errorf("edit = %s, want the open spelling and its version", got)
	}
	s.notify(methodDidChange, map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": 4},
		"contentChanges": []any{map[string]any{"text": "typed\n"}},
	})
	frames, got := execute(s, 3, CommandApplyPatch, bundleArg(root))
	refusedWith(t, "apply", &got, "patch-stale")
	askedNothing(t, frames)
	finishOK(t, s, 4)
}

// TestPackManifestWithBytesAfterTheValue pins a syntax diagnostic for what
// follows the manifest, and none for trailing whitespace.
func TestPackManifestWithBytesAfterTheValue(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	s := ready(t, newConfig(root), root)
	const manifest = `{"schema_version":"1","name":"acme/team","version":"1.0.0","lenses":[{"id":"a"}]}`
	for i, name := range []string{".verdict/packs/team/pack.json", "packs/team/pack.json"} {
		uri := fileURI(root, name)
		writeFile(t, root, name, manifest+"\nx\n")
		mark := len(s.snapshot())
		openDoc(s, uri, 1, manifest+"\nx\n")
		wantText(t, name, publishedFor(t, s.barrier(3+2*i, mark), uri),
			"verdict pack|schema|1|1:0-1:1|not one JSON value")
		mark = len(s.snapshot())
		s.notify(methodDidSave, map[string]any{
			"textDocument": map[string]any{"uri": uri}, "text": manifest + " \n\n",
		})
		if got := publishedFor(t, s.barrier(4+2*i, mark), uri); strings.Contains(got, "not one JSON value") {
			t.Errorf("%s with trailing whitespace = %q", name, got)
		}
	}
	finishOK(t, s, 7)
}

// TestAFolderChangeKeepsServedPackDiagnostics: adding an unrelated folder
// leaves a served pack's schema and test diagnostics alone, and removing its
// folder clears them.
func TestAFolderChangeKeepsServedPackDiagnostics(t *testing.T) {
	t.Parallel()
	first, second := fixtureRoot(t), fixtureRoot(t)
	writeEvalPack(t, first, "packs/team", `{"rules":["missing"]}`)
	writeFile(t, first, ".verdict/packs/team/pack.json", badManifest)
	s, _ := workspaceSession(t, map[string]any{"workspaceFolders": []any{folder(first)}})
	s.notify(methodInitialized, map[string]any{})
	manifest := fileURI(first, ".verdict/packs/team/pack.json")
	expect := fileURI(first, "packs/team/evals/case/expect.json")
	openDoc(s, manifest, 1, badManifest)
	execute(s, 2, CommandPackTest, map[string]any{"uri": fileURI(first, "packs/team/pack.json")})
	mark := len(s.snapshot())
	s.notify(methodDidChangeRoots, map[string]any{"event": map[string]any{"added": []any{folder(second)}}})
	added := fileURI(second, "notes.txt") + " v- " + sigCrit
	testenv.Until(t, func() bool { return strings.Contains(summarize(publishes(t, s.snapshot()[mark:])), added) })
	for _, uri := range []string{manifest, expect} {
		if got := publishedFor(t, s.snapshot()[mark:], uri); got != "none" {
			t.Errorf("%s was republished as %q after an unrelated folder arrived", uri, got)
		}
	}
	mark = len(s.snapshot())
	s.notify(methodDidChangeRoots, map[string]any{"event": map[string]any{"removed": []any{folder(first)}}})
	for _, uri := range []string{manifest, expect} {
		testenv.Until(t, func() bool { return publishedFor(t, s.snapshot()[mark:], uri) == "" })
	}
	finishOK(t, s, 3)
}

// TestPackRunForARemovedRootIsDropped: a test that outlives its folder
// publishes nothing.
func TestPackRunForARemovedRootIsDropped(t *testing.T) {
	t.Parallel()
	root, gone := fixtureRoot(t), fixtureRoot(t)
	s := ready(t, newConfig(root), root)
	found := []packFinding{{severity: severityError, code: "case", message: "FAIL case"}}
	for _, tc := range []struct {
		root, want string
		barrier    int
	}{
		{gone, "none", 3},
		{root, "verdict pack test|case|1|0:0-1:0|FAIL case", 4},
	} {
		mark := len(s.snapshot())
		s.server.publishPackRun(&packTarget{
			root: newServedRoot(tc.root, runtime.GOOS == "windows"), rel: "packs/team",
		}, found)
		uri := fileURI(tc.root, "packs/team/pack.json")
		wantText(t, "published", publishedFor(t, s.barrier(tc.barrier, mark), uri), tc.want)
	}
	finishOK(t, s, 5)
}

// TestAnUnsavedNewFileBlocksItsCreate: with neither spelling on disk nothing
// says whether they are one file, so an unsaved New.txt refuses a patch that
// creates new.txt, on any filesystem.
func TestAnUnsavedNewFileBlocksItsCreate(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	writeFile(t, root, ".verdict/state/local-1/fix.patch", "diff --git a/new.txt b/new.txt\nnew file mode 100644\n"+
		"index 0000000000000000000000000000000000000000..ce013625030ba8dba906f756967f9e9ca394464a\n"+
		"--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1 @@\n+hello\n")
	s := edits(t, newConfig(root), root, editor())
	openDoc(s, fileURI(root, "New.txt"), 1, "typed, never saved\n")
	frames, got := execute(s, 3, CommandApplyPatch, bundleArg(root))
	refusedWith(t, "apply", &got, "patch-stale")
	askedNothing(t, frames)
	finishOK(t, s, 4)
}
