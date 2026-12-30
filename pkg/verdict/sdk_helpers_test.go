package verdict_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/testenv"
	"github.com/stainless-code/verdict/pkg/verdict"
)

func TestMain(m *testing.M) {
	os.Exit(testenv.Main(m))
}

var sdkNow = time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)

const sdkAt = "2026-11-02T12:00:00Z"

const (
	sdkHeadA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sdkBaseB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	sdkSigCrit = "c111111111111111111111111111111111111111"
	sdkSigImp  = "b222222222222222222222222222222222222222"
	sdkSigAddr = "d444444444444444444444444444444444444444"
)

func sdkFinding(sig, status, severity, rigor string) string {
	return `{"kind":"inline","path":"notes.txt","side":"RIGHT","line":2,` +
		`"anchored":true,"body":"Usable body here with enough substance.","suggestion":null,` +
		`"inBounds":true,"rigor":"` + rigor + `","severity":"` + severity + `",` +
		`"sig":"` + sig + `","sig_version":"1","firstSeen":"aaaaaaa","lastSeen":"aaaaaaa",` +
		`"status":"` + status + `","rationale":"","history":[]}`
}

func sdkStore() string {
	return "[" + sdkFinding(sdkSigCrit, "open", "critical", "walked") + "," +
		sdkFinding(sdkSigImp, "open", "important", "pointed") + "," +
		sdkFinding(sdkSigAddr, "addressed", "important", "walked") + "]"
}

const sdkDiff = `diff --git a/notes.txt b/notes.txt
index 1111111..2222222 100644
--- a/notes.txt
+++ b/notes.txt
@@ -1,3 +1,3 @@
 top
-old line
+new line
 bottom
`

func writePRBundle(t *testing.T, pr string) {
	t.Helper()
	writeFile(".verdict/state/"+pr+"/PR.json",
		`{"state":"OPEN","headRefOid":"`+sdkHeadA+`","baseRefOid":"`+sdkBaseB+`",`+
			`"author":{"login":"teammate"}}`)
	writeFile(".verdict/state/"+pr+"/full.diff", sdkDiff)
}

func writeFindings(t *testing.T, pr, store string) {
	t.Helper()
	writeFile(".verdict/state/"+pr+"/findings.json", store)
}

func sdkInvocation(pr string) verdict.Invocation {
	return verdict.Invocation{Repo: "acme/app", PR: pr}
}

func newSDKClient(progress verdict.Progress, cmdr verdict.Commander) *verdict.Client {
	c := verdict.New(verdict.Options{
		Now:       func() time.Time { return sdkNow },
		Progress:  progress,
		Commander: cmdr,
	})

	verdict.SetRepoRootForTest(c, func(context.Context) (string, error) { return ".", nil })
	return c
}

type recordedProgress struct {
	human []string
	warn  []string
	diag  []string
}

func (p *recordedProgress) Human(line string) { p.human = append(p.human, line) }

func (p *recordedProgress) Warn(msg string) { p.warn = append(p.warn, msg) }

func (p *recordedProgress) Diag(line string) { p.diag = append(p.diag, line) }

func (p *recordedProgress) joinedHuman() string { return strings.Join(p.human, "\n") }

type cannedRule struct {
	tokens []string
	result verdict.CommandResult
}

type fakeCommander struct {
	t     *testing.T
	rules []cannedRule
	calls [][]string
}

func (f *fakeCommander) Run(_ context.Context, cmd *verdict.Command) (verdict.CommandResult, error) {
	f.t.Helper()
	if isContentRead(cmd) {
		if res, ok := sdkGitAnswer(cmd); ok {
			return res, nil
		}
	}
	argv := sdkArgv(cmd.Argv)
	if slices.Equal(argv, append([]string{"git"}, gitcmd.ListFilters...)) {
		return verdict.CommandResult{ExitCode: 1}, nil
	}
	f.calls = append(f.calls, argv)
	joined := strings.Join(liveDiffArgv(argv), " ")
	for _, rule := range f.rules {
		if containsAll(joined, rule.tokens) {
			return rule.result, nil
		}
	}
	f.t.Fatalf("unexpected command: %q", joined)
	return verdict.CommandResult{}, nil
}

func liveDiffArgv(argv []string) []string {
	cached := slices.Index(argv, "--cached")
	if len(argv) < 3 || argv[1] != "diff" || cached < 1 || cached+1 == len(argv) {
		return argv
	}
	return slices.Concat(argv[:cached], []string{"HEAD"}, argv[cached+2:])
}

func containsAll(s string, tokens []string) bool {
	for _, token := range tokens {
		if !strings.Contains(s, token) {
			return false
		}
	}
	return true
}

func (f *fakeCommander) spawned(token string) bool {
	for _, argv := range f.calls {
		if strings.Contains(strings.Join(argv, " "), token) {
			return true
		}
	}
	return false
}

func decodeData(t *testing.T, data json.RawMessage) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("data is not one JSON object: %v\n%s", err, data)
	}
	return doc
}

func asMap(t *testing.T, v any, what string) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s = %v, want an object", what, v)
	}
	return m
}

func asSlice(t *testing.T, v any, what string) []any {
	t.Helper()
	a, ok := v.([]any)
	if !ok {
		t.Fatalf("%s = %v, want an array", what, v)
	}
	return a
}

func assertNumbers(t *testing.T, doc map[string]any, want map[string]float64) {
	t.Helper()
	for key, value := range want {
		got, ok := doc[key].(float64)
		if !ok || got != value {
			t.Errorf("data.%s = %v, want %v", key, doc[key], value)
		}
	}
}

func assertFields(t *testing.T, doc map[string]any, want map[string]any) {
	t.Helper()
	for key, value := range want {
		if doc[key] != value {
			t.Errorf("data.%s = %v, want %v", key, doc[key], value)
		}
	}
}

func requireNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func requireRefusal(t *testing.T, err error, code, hint string) {
	t.Helper()
	ref, ok := errors.AsType[*verdict.RefusalError](err)
	if !ok {
		t.Fatalf("err = %v, want *verdict.RefusalError", err)
	}
	if ref.Code != code {
		t.Errorf("code = %q, want %q", ref.Code, code)
	}
	if ref.Hint != hint {
		t.Errorf("hint = %q, want %q", ref.Hint, hint)
	}
	if ref.Message == "" {
		t.Error("message is empty, want the refusal text")
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func splitLines(s string) []string {
	var out []string
	for line := range strings.SplitSeq(s, "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.WaitDelay = time.Minute
	cmd.Dir = dir
	cmd.Env = testenv.Base(map[string]string{
		"GIT_AUTHOR_NAME":     "sdk",
		"GIT_AUTHOR_EMAIL":    "sdk@test",
		"GIT_COMMITTER_NAME":  "sdk",
		"GIT_COMMITTER_EMAIL": "sdk@test",
	})
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func gitHead(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "rev-parse", "HEAD")
	cmd.Dir = dir
	cmd.Env = testenv.Base(nil)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func sdkGitRepo(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	gitRun(t, dir, "init", "-q")
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-qm", "seed")
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func calibrateStore() string {
	return "[" + calibrateFinding(sdkSigCrit, "addressed", "critical",
		"Fixed body here with enough substance.", `["r-a1"]`) + "," +
		calibrateFinding(sdkSigImp, "open", "important",
			"Open body here with enough substance.", `[]`) + "," +
		calibrateFinding(sdkSigAddr, "false-positive", "important",
			"Unseen body here with enough substance.", `["r-a2"]`) + "]"
}

func calibrateFinding(sig, status, severity, body, kb string) string {
	return `{"kind":"inline","path":"notes.txt","side":"RIGHT","line":2,` +
		`"anchored":true,"body":"` + body + `","suggestion":null,` +
		`"inBounds":true,"rigor":"walked","severity":"` + severity + `",` +
		`"sig":"` + sig + `","sig_version":"1","firstSeen":"aaaaaaa","lastSeen":"aaaaaaa",` +
		`"status":"` + status + `","rationale":"","history":[],"kb":` + kb + `}`
}
