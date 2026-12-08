package extensioncore_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	extensioncore "github.com/stainless-code/verdict/internal/core/extension"
)

// unstartable starts nothing.
type unstartable struct{}

func (unstartable) Run(context.Context, *core.Command) (core.Result, error) {
	return core.Result{}, errors.New("nothing starts here")
}

// programless runs everything but the extension itself, which cannot start.
type programless struct{}

func (programless) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if slices.Contains(cmd.Argv, "verdict-limits") {
		return unstartable{}.Run(ctx, cmd)
	}
	return coreexec.Watchdog{}.Run(ctx, cmd)
}

// TestKitNeedsARun pins that a program that never ran passes no case, not even
// the one that asks it to report nothing.
func TestKitNeedsARun(t *testing.T) {
	requireSandbox(t)
	ext := fixture(t, "exit 0")
	h := host(t, "")
	h.Commander = programless{}
	got, err := h.Conform(t.Context(), &ext)
	if got != nil {
		t.Errorf("a result for a program that never ran: %+v", got)
	}
	wantRefusal(t, err, "extension-sandbox-unavailable", "could not be run")
}

// refusing answers the two probes that must be refused with these lines.
func refusing(version, method []string) string {
	say := func(lines []string) string { return "printf '%s\\n' '" + strings.Join(lines, "' '") + "'" }
	return `request=$(cat)
case $request in
*0-verdict-conformance*) ` + say(version) + ` ;;
*verdict-conformance-unknown*) ` + say(method) + ` ;;
esac`
}

// judgedAs requires the named cases to have passed or not, and no case to
// repeat the secret.
func judgedAs(t *testing.T, cases []extensioncore.CaseResult, want map[string]bool) {
	t.Helper()
	for _, c := range cases {
		lacks(t, c.ID, c.Detail, "hunter2hunter2")
		if passed, judged := want[c.ID]; judged && c.Passed != passed {
			t.Errorf("%s: passed = %v (%s), want %v", c.ID, c.Passed, c.Detail, passed)
		}
	}
}

// TestKitHoldsAnErrorToItsShape pins the kit's reading of a refusal: the whole
// frame a scan would accept, and a reason that repeats no secret.
func TestKitHoldsAnErrorToItsShape(t *testing.T) {
	requireSandbox(t)
	const version = `{"type":"error","code":"unsupported-protocol","message":"no"}`
	const method = `{"type":"error","code":"unknown-method","message":"no"}`
	impostor := strings.Replace(hello, `"name":"t"`, `"name":"hunter2hunter2"`, 1)
	for name, tc := range map[string]struct {
		script          string
		version, method bool
	}{
		"well formed": {script: refusing([]string{version}, []string{hello, method}), version: true, method: true},
		"extra field and no message": {script: refusing(
			[]string{`{"type":"error","code":"unsupported-protocol","message":"no","extra":1}`},
			[]string{hello, `{"type":"error","code":"unknown-method"}`})},
		"another's hello": {script: refusing([]string{version}, []string{impostor, method}), version: true},
	} {
		t.Run(name, func(t *testing.T) {
			ext := fixture(t, tc.script)
			got, err := host(t, "").Conform(t.Context(), &ext)
			if err != nil {
				t.Fatal(err)
			}
			judgedAs(t, got.Cases, map[string]bool{"unknown-version": tc.version, "unknown-method": tc.method})
		})
	}
}

// TestKitTellsSilenceFromACrash pins that a program given no request may end
// quietly or say why it failed, and that dying without a word is a failure.
func TestKitTellsSilenceFromACrash(t *testing.T) {
	requireSandbox(t)
	const sorry = `{"type":"error","code":"no-request","message":"no request came"}`
	on := func(body string) string {
		return `request=$(cat)
case $request in
*'"type":"request"'*) ;;
*) ` + body + ` ;;
esac`
	}
	for name, tc := range map[string]struct {
		script string
		passes bool
	}{
		"ends quietly":        {script: on("exit 0"), passes: true},
		"says why":            {script: on("printf '%s\\n' '" + hello + "' '" + sorry + "'; exit 1"), passes: true},
		"exits non-zero":      {script: on("exit 1")},
		"killed":              {script: on("kill -KILL $$")},
		"crashes after hello": {script: on("printf '%s\\n' '" + hello + "'; exit 70")},
	} {
		t.Run(name, func(t *testing.T) {
			ext := fixture(t, tc.script)
			got, err := host(t, "").Conform(t.Context(), &ext)
			if err != nil {
				t.Fatal(err)
			}
			judgedAs(t, got.Cases, map[string]bool{"no-request": tc.passes})
		})
	}
}

// TestCandidatePathsAreRedacted pins that a file named like a secret does not
// carry it into the report.
func TestCandidatePathsAreRedacted(t *testing.T) {
	requireSandbox(t)
	const name = "hunter2hunter2.go"
	ext := fixture(t, answering(`{"type":"result","status":"complete","candidates":[`+
		`{"rule_id":"r","path":"`+name+`","line":1,"severity":"informational","message":"m"}]}`))
	seen := extensioncore.Content{
		Fill: func(_ context.Context, view string) ([]string, error) {
			return []string{name}, os.WriteFile(filepath.Join(view, name), []byte("one\n"), 0o600)
		},
	}
	got, err := host(t, "").Scan(t.Context(), &ext, seen)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Candidates) != 1 {
		t.Fatalf("candidates = %+v", got.Candidates)
	}
	lacks(t, "the candidate's path", got.Candidates[0].Path, "hunter2hunter2")
}

// TestAnUninspectableCheckoutIsRefused pins that a checkout git cannot describe
// is not treated as no checkout: the program would be able to read it.
func TestAnUninspectableCheckoutIsRefused(t *testing.T) {
	requireSandbox(t)
	ext := fixture(t, "exit 0")
	body, err := json.Marshal(map[string]any{"extensions": map[string]any{
		"t": map[string]any{"kind": "evidence", "path": ext.Path, "sha256": ext.SHA256},
	}})
	if err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(t.TempDir(), "settings.json")
	root := t.TempDir()
	if err := errors.Join(os.WriteFile(settings, body, 0o600), os.Mkdir(filepath.Join(root, ".git"), 0o700)); err != nil {
		t.Fatal(err)
	}
	request := func(root string) *extensioncore.TestRequest {
		return &extensioncore.TestRequest{
			Runtime: &core.Runtime{Commander: unstartable{}}, RepoRoot: root, Name: "t",
			SettingsPath: settings, Runner: coreexec.Watchdog{}, Environ: []string{"HOME=" + t.TempDir()},
		}
	}
	_, err = extensioncore.Test(t.Context(), request(root))
	wantRefusal(t, err, "extension-sandbox-unavailable", "the checkout cannot be inspected")
	if _, err := extensioncore.Test(t.Context(), request(t.TempDir())); err != nil {
		t.Errorf("outside a checkout there is nothing to inspect: %v", err)
	}
}
