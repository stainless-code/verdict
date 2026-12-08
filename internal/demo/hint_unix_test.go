//go:build unix

package demo

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	democore "github.com/stainless-code/verdict/internal/core/demo"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testenv"
	"github.com/stainless-code/verdict/internal/testkit"
)

// TestDemoHintNamesOnlyDemosFlagsAndFiles holds demo's `try:` lines against
// what demo really has: no --print and no agent arguments, and a
// launcher.json that outlives the refusal only under --keep.
func TestDemoHintNamesOnlyDemosFlagsAndFiles(t *testing.T) {
	for _, tc := range []struct {
		code  string
		exit  string
		names []string
	}{
		{code: "agent-failed", exit: "1", names: []string{"--agent", "--keep", "launcher.json"}},
		{code: "no-review-artifact", exit: "0", names: []string{"--agent", "--keep", "launcher.json", "review.json"}},
	} {
		t.Run(tc.code, func(t *testing.T) { checkDemoHint(t, tc.code, tc.exit, tc.names) })
	}
}

// checkDemoHint refuses one demo twice, without and with --keep, and holds the
// line against what each run left behind.
func checkDemoHint(t *testing.T, wantCode, exit string, names []string) {
	t.Helper()
	tmp := demoCheckout(t, "claude", declines(exit))
	diag := runDecliningDemo(t, wantCode, "--agent", "claude")
	if got := testkit.HintNames(diag); !slices.Equal(got, names) {
		t.Errorf("try: line names %q, want %q\n%s", got, names, diag)
	}
	if left := launcherRecords(t, tmp); len(left) != 0 {
		t.Errorf("a demo without --keep left %q; the hint need not name --keep", left)
	}
	runDecliningDemo(t, wantCode, "--agent", "claude", "--keep")
	assertKeptTail(t, tmp)
}

func assertKeptTail(t *testing.T, tmp string) {
	t.Helper()
	kept := launcherRecords(t, tmp)
	if len(kept) != 1 {
		t.Fatalf("--keep left %q, want one launcher.json", kept)
	}
	raw, err := os.ReadFile(kept[0])
	if err != nil || !strings.Contains(string(raw), "stub: declined") {
		t.Errorf("launcher.json = %q (%v), want the agent's own words", raw, err)
	}
}

// cleanReview is a review of the fixture's one hunk that demo accepts, so a
// script that spoils one thing about it earns that refusal alone.
const cleanReview = `{"schema_version":"1","summary":"> ✅ no findings Reviewed the diff.",` +
	`"findings":[],"receipts":[{"hunk":"notes.txt\tNEW\t1\t1","quote":"new"}]}`

// declines is an agent that refuses on stderr, writes nothing, and exits with
// exit.
func declines(exit string) string { return "echo 'stub: declined' >&2\nexit " + exit }

// TestDemoLaunchRefusalsNameOnlyDemosFlags drives the refusals an agent can
// put demo in through the shipped services, so each line is held against a
// code demo really emits.
func TestDemoLaunchRefusalsNameOnlyDemosFlags(t *testing.T) {
	writes := func(body string) string {
		return "printf '%s' '" + body + "' >.verdict/state/local-demo/review.json"
	}
	rerun := []string{"--agent", "--keep"}
	// No agent with an identity probe is verified for the Linux review
	// sandbox's network, so there kilo stops before its probe.
	unprobed := "agent-mismatch"
	if runtime.GOOS == "linux" {
		unprobed = "review-sandbox-unavailable"
	}
	for _, tc := range []demoLaunch{
		{
			code: "agent-failed", script: "echo \"You've hit your limit · resets 4pm (UTC)\" >&2\nexit 1",
			cause: "the agent hit its usage limit", names: []string{"--agent"},
		},
		{code: unprobed, agent: "kilo", script: "echo another tool", names: []string{"--agent"}},
		{code: "agent-runs-code", agent: "crush", script: "exit 1", names: []string{"--agent", "--allow-agent-tooling"}},
		{code: "agent-has-shell", agent: "codex", script: "exit 1", names: []string{"--agent", "--allow-agent-shell"}},
		// The two ways the repair rounds end on a malformed review: a round
		// that repeats the last one's bytes, and a spent round cap.
		{
			code: "repair-exhausted", cause: "byte-identical to round 1",
			script: writes(`{"schema_version":"1"}`), names: rerun,
		},
		// The second directive carries the fix list, so its length tells the
		// rounds apart. A process id would not: the Linux review sandbox gives
		// every round a fresh PID namespace.
		{
			code: "bad-review-input", cause: "repair exhausted after 2 round(s)",
			script: `for arg in "$@"; do prompt="$arg"; done
printf '{"schema_version":"1","round":%s}' "${#prompt}" >.verdict/state/local-demo/review.json`,
			names: rerun,
		},
		{
			code:   "review-insufficient",
			script: writes(`{"schema_version":"1","summary":"> ✅ no findings Reviewed.","findings":[],"receipts":[]}`),
			names:  rerun,
		},
		{
			code:   "stale-review-artifact",
			script: writes(cleanReview) + "\ntouch -t 202001010000 .verdict/state/local-demo/review.json",
			names:  rerun,
		},
		{
			code:   "bad-validation",
			script: writes(cleanReview) + "\nprintf '{' >.verdict/state/local-demo/validation.json",
			names:  rerun,
		},
	} {
		t.Run(tc.code, func(t *testing.T) { checkDemoLaunch(t, &tc) })
	}
}

// hungDemoAgent lets Git prepare the real snapshot and waits for the agent
// deadline on the fake clock. Watchdog process kills are tested in core/exec.
type hungDemoAgent struct{}

// SimulatesProcesses: no agent process exists to box, and a box's proxy would
// open a real listener inside the synctest bubble.
func (hungDemoAgent) SimulatesProcesses() bool { return true }

func (hungDemoAgent) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if cmd.GracePeriod == 0 {
		return (coreexec.Watchdog{}).Run(ctx, cmd)
	}
	<-ctx.Done()
	return core.Result{ExitCode: 137, TimedOut: errors.Is(ctx.Err(), context.DeadlineExceeded)}, nil
}

func TestDemoWatchdogTimeoutNamesTimeoutFlag(t *testing.T) {
	demoCheckout(t, "claude", "exit 7")
	synctest.Test(t, checkDemoWatchdogHint)
}

func checkDemoWatchdogHint(t *testing.T) {
	t.Helper()
	r, _, diag := newRunner(t, false)
	r.Human = r.Diag
	r.Rentry = rentry("", "claude")
	in := readcommon.Request{Runtime: &core.Runtime{Env: map[string]string{
		"HOME": os.Getenv("HOME"), "XDG_CONFIG_HOME": os.Getenv("XDG_CONFIG_HOME"),
	}}}
	req := demoRequest(t.Context(), r, &in, flags{agent: "claude", timeout: "1"})
	req.AgentCommander = hungDemoAgent{}
	_, ref := democore.Run(t.Context(), req)
	if ref == nil || ref.Code != "agent-timeout" {
		t.Fatalf("demo refusal = %v, want agent-timeout", ref)
	}
	if code := refuse(r, ref); code != cli.ExitRefused {
		t.Errorf("rendered exit = %d, want %d", code, cli.ExitRefused)
	}
	if !strings.Contains(diag.String(), "claude ran past the 1s watchdog and was killed") {
		t.Errorf("refusal does not name the agent watchdog:\n%s", diag)
	}
	if got := testkit.HintNames(diag.String()); !slices.Equal(got, []string{"--timeout"}) {
		t.Errorf("hint names %q, want --timeout:\n%s", got, diag)
	}
}

func TestDemoSnapshotTimeoutNamesGit(t *testing.T) {
	demoCheckout(t, "claude", "exit 7")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	writeDemoFile(t, filepath.Join(bin, "git"), `#!/bin/sh
case "$*" in *"ls-files -z --stage"*) exec /bin/sleep 30 ;; esac
exec "$VERDICT_TEST_REAL_GIT" "$@"
`, 0o700)
	t.Setenv("VERDICT_TEST_REAL_GIT", git)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	diag := runDecliningDemo(t, "agent-timeout", "--agent", "claude", "--timeout", "1")
	if !strings.Contains(diag, "Git timed out") || !strings.Contains(diag, "the agent did not start") {
		t.Errorf("refusal does not name snapshot timeout:\n%s", diag)
	}
	if got := testkit.HintNames(diag); !slices.Equal(got, []string{"--timeout"}) || !strings.Contains(diag, "lock files") {
		t.Errorf("hint names %q, want Git troubleshooting and --timeout:\n%s", got, diag)
	}
}

// demoLaunch is one agent behavior and the refusal it puts demo in: cause is
// the text that tells apart two stops sharing a script shape.
type demoLaunch struct {
	code   string
	agent  string
	script string
	cause  string
	names  []string
}

func checkDemoLaunch(t *testing.T, tc *demoLaunch) {
	t.Helper()
	agent := cmp.Or(tc.agent, "claude")
	demoCheckout(t, agent, tc.script)
	diag := runDecliningDemo(t, tc.code, "--agent", agent)
	if !strings.Contains(diag, tc.cause) {
		t.Errorf("refusal does not say %q\n%s", tc.cause, diag)
	}
	if got := testkit.HintNames(diag); !slices.Equal(got, tc.names) {
		t.Errorf("try: line names %q, want %q\n%s", got, tc.names, diag)
	}
}

// TestDemoOverCapHintNamesNoRangeFlag drives the byte cap, which refuses
// before any launch, through demo's own fetch.
func TestDemoOverCapHintNamesNoRangeFlag(t *testing.T) {
	demoCheckout(t, "claude", declines("1"))
	t.Setenv("REVIEW_MAX_BYTES", "10")
	diag := runDecliningDemo(t, "diff-too-large", "--agent", "claude")
	if got := testkit.HintNames(diag); len(got) != 0 || !strings.Contains(diag, "REVIEW_MAX_BYTES") {
		t.Errorf("try: line names %q, want the byte cap and no flag\n%s", got, diag)
	}
}

// TestDemoAcceptsTheFlagsItsHintsName keeps the names above honest: a flag
// demo's parser stopped taking must leave its hints too.
func TestDemoAcceptsTheFlagsItsHintsName(t *testing.T) {
	r, _, diag := newRunner(t, false)
	if _, _, bad := parseFlags(r, []string{
		"--agent", "claude", "--keep", "--timeout", "900", "--allow-agent-tooling", "--allow-agent-shell",
	}); bad {
		t.Errorf("demo refuses flags its hints name: %s", diag)
	}
}

// demoCheckout stands the test in a checkout with one uncommitted change, with
// script standing in for the agent binary. It returns the directory the demo
// builds its disposable root under.
func demoCheckout(t *testing.T, agent, script string) string {
	t.Helper()
	repo := t.TempDir()
	notes := filepath.Join(repo, "notes.txt")
	writeDemoFile(t, notes, "old\n", 0o600)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir, cmd.Env = repo, testenv.Base(nil)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("add", "notes.txt")
	git("commit", "-qm", "feat: base")
	writeDemoFile(t, notes, "new\n", 0o600)

	bin := t.TempDir()
	writeDemoFile(t, filepath.Join(bin, agent), "#!/bin/sh\n"+script+"\n", 0o700)
	tmp := t.TempDir()
	t.Chdir(repo)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	testenv.ClearAgentEnv(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TMPDIR", tmp)
	return tmp
}

func writeDemoFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// runDecliningDemo runs the adapter and returns what it printed for the
// refusal it must end in.
func runDecliningDemo(t *testing.T, wantCode string, args ...string) string {
	t.Helper()
	r, out, diag := newRunner(t, false)
	env := map[string]string{
		"HOME": os.Getenv("HOME"), "XDG_CONFIG_HOME": os.Getenv("XDG_CONFIG_HOME"),
		"REVIEW_MAX_BYTES": os.Getenv("REVIEW_MAX_BYTES"),
	}
	code := Run(t.Context(), r, args, readcommon.Request{Runtime: &core.Runtime{Env: env}})
	if code != cli.ExitRefused || r.RefusalCode() != wantCode {
		t.Fatalf("demo %q = %d %q, want a %s refusal\nstdout: %s\nstderr: %s",
			args, code, r.RefusalCode(), wantCode, out, diag)
	}
	return diag.String()
}

func launcherRecords(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == "launcher.json" {
			found = append(found, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}
