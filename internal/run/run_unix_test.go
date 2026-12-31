//go:build unix

package run

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	runcore "github.com/stainless-code/verdict/internal/core/run"
	"github.com/stainless-code/verdict/internal/egress"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/record"
	"github.com/stainless-code/verdict/internal/testenv"
)

// These tests spawn a real fake agent through the production watchdog. No real
// agent CLI and no model is ever invoked: the fake is this test binary, symlinked
// into a PATH directory under an agent's name and switched into fake mode by an
// environment variable, so the child observes the exact argv (argv[0] included)
// the launcher built. A shell script cannot do that: the kernel replaces a
// script's argv[0] with the interpreter's script path.

const fakeModeEnv = "VERDICT_TEST_FAKE_AGENT"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == egress.RelayFlag {
		os.Exit(egress.Relay(os.Args[2:], os.Stderr))
	}
	if mode := os.Getenv(fakeModeEnv); mode != "" {
		os.Exit(fakeAgent(mode))
	}
	runcore.OthersWrite = testenv.PastSystemTemp(runcore.OthersWrite)
	os.Exit(m.Run())
}

func fakeAgent(mode string) int {
	if code := recordArgv(); code != 0 {
		return code
	}
	switch mode {
	case "write":
		return copyReview()
	case "leave":
		if code := copyReview(); code != 0 {
			return code
		}
		return leaveBehind(os.Getenv("FAKE_LEFTOVER"))
	case "diagnostic":
		fmt.Fprint(os.Stdout, os.Getenv("FAKE_STDOUT"))
		time.Sleep(streamGap)
		fmt.Fprint(os.Stderr, os.Getenv("FAKE_STDERR"))
		return 7
	case "diagnostic, stderr first":
		fmt.Fprint(os.Stderr, os.Getenv("FAKE_STDERR"))
		time.Sleep(streamGap)
		fmt.Fprint(os.Stdout, os.Getenv("FAKE_STDOUT"))
		return 7
	case "exit":
		fmt.Fprintln(os.Stderr, "fake agent: the model refused the request")
		code, err := strconv.Atoi(os.Getenv("FAKE_EXIT"))
		if err != nil {
			fmt.Fprintln(os.Stderr, "fake agent: bad FAKE_EXIT:", err)
			return 93
		}
		return code
	case "sleep":
		time.Sleep(30 * time.Second)
		return 0
	default:
		return 0
	}
}

// streamGap keeps what the fake writes to its two streams in order: verdict
// reads each through a pipe of its own.
const streamGap = 50 * time.Millisecond

func argvBytes(argv []string) []byte {
	return []byte(strings.Join(argv, "\x00") + "\x00")
}

type fixture struct {
	root string
	dir  string
	bin  string
	slug string
}

const bundleSlug = "local-work"

const validReview = `{"schema_version":"1","summary":"> ✅ no findings Reviewed the diff and found nothing worth flagging.","findings":[],` +
	`"receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new"}]}`

const fixtureDiff = "diff --git a/notes.txt b/notes.txt\nindex 1111111..2222222 100644\n" +
	"--- a/notes.txt\n+++ b/notes.txt\n@@ -1,3 +1,3 @@\n top\n-old\n+new\n bottom\n"

func newFixture(t *testing.T) *fixture {
	t.Helper()
	// macOS keeps its temp folder behind a link, and no checkout is named by one.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".verdict", "state", bundleSlug)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "source.json"),
		`{"head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","head_ref":"work"}`)
	writeFile(t, filepath.Join(dir, "full.diff"), fixtureDiff)
	testenv.Checkout(t, root)
	testenv.ClearAgentEnv(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return &fixture{root: root, dir: dir, bin: t.TempDir(), slug: bundleSlug}
}

func (f *fixture) plant(t *testing.T, mode string) string {
	t.Helper()
	return f.plantAs(t, "claude", mode)
}

func (f *fixture) plantAs(t *testing.T, binary, mode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve the test binary: %v", err)
	}
	if err := os.Symlink(exe, filepath.Join(f.bin, binary)); err != nil {
		t.Fatalf("link the fake agent: %v", err)
	}
	stateDir := filepath.Join(os.Getenv("HOME"), "."+binary)
	if binary == "claude" {
		stateDir = filepath.Join(stateDir, "debug")
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	argvFile := filepath.Join(stateDir, "argv")
	t.Setenv("FAKE_ARGV", argvFile)
	t.Setenv("FAKE_ARTIFACT", filepath.Join(".verdict", "state", f.slug, "review.json"))
	t.Setenv(fakeModeEnv, mode)
	t.Setenv("PATH", f.bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return argvFile
}

func (f *fixture) plantUnrunnable(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.bin, "claude"), []byte("#!/nonexistent/interpreter\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", f.bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func (f *fixture) pathless(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
}

func recordArgv() int {
	path := os.Getenv("FAKE_ARGV")
	if path == "" {
		return 0
	}
	if err := os.WriteFile(path, argvBytes(os.Args), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "fake agent: write argv:", err)
		return 90
	}
	return 0
}

func copyReview() int {
	body, err := os.ReadFile(os.Getenv("FAKE_REVIEW_SRC"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake agent: read review:", err)
		return 91
	}
	if err := os.WriteFile(os.Getenv("FAKE_ARTIFACT"), body, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "fake agent: write review:", err)
		return 92
	}
	return 0
}

// leaveBehind starts script and exits without waiting for it.
func leaveBehind(script string) int {
	left := exec.CommandContext(context.Background(), "sh", "-c", script)
	left.Stdout, left.Stderr = os.Stdout, os.Stderr
	if err := left.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "fake agent: leave a process:", err)
		return 94
	}
	_ = os.WriteFile(os.Getenv("FAKE_LEFTOVER_PID"), []byte(strconv.Itoa(left.Process.Pid)), 0o600) //nolint:errcheck // the sandbox ends its own
	return 0
}

func (f *fixture) writeReviewSrc(t *testing.T) {
	t.Helper()
	path := filepath.Join(f.bin, "review-src.json")
	writeFile(t, path, validReview)
	t.Setenv("FAKE_REVIEW_SRC", path)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(testenv.MaybeFindingsReview(path, content)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runVerb(t *testing.T, f *fixture, args ...string) (int, string, string) {
	t.Helper()
	jsonMode := false
	local := make([]string, 0, len(args))
	for i, a := range args {
		if a == "--" {
			local = append(local, args[i:]...)
			break
		}
		if a == "--json" {
			jsonMode = true
			continue
		}
		local = append(local, a)
	}
	r, out, diag := testRunner()
	r.JSONMode = jsonMode
	if jsonMode {
		r.Human = diag
	}
	local = append([]string{"--finders", "1"}, local...)
	code := Run(context.Background(), r, local, readcommon.Request{
		Runtime: &core.Runtime{Env: map[string]string{"HOME": os.Getenv("HOME"), "XDG_CONFIG_HOME": os.Getenv("XDG_CONFIG_HOME")}},
		Repo:    "acme/app", Pr: f.slug, Root: &f.root, RepoRoot: f.root,
	})
	testenv.SkipRefusedSandbox(t, out.String()+diag.String())
	return code, out.String(), diag.String()
}

func readArgv(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the child's argv: %v", err)
	}
	trimmed := strings.TrimSuffix(string(raw), "\x00")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\x00")
}

func launcherRecord(t *testing.T, dir string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "launcher.json"))
	if err != nil {
		t.Fatalf("read launcher.json: %v", err)
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		t.Fatalf("decode launcher.json: %v", err)
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		t.Fatalf("launcher.json is not an object: %s", raw)
	}
	return m
}

func asInt(t *testing.T, v any) int {
	t.Helper()
	text := fmt.Sprint(v)
	n, err := strconv.Atoi(text)
	if err != nil {
		t.Fatalf("value %v is not an integer", v)
	}
	return n
}

func TestRunLaunchesAndHandsOff(t *testing.T) {
	f := newFixture(t)
	f.plant(t, "write")
	f.writeReviewSrc(t)

	code, out, errOut := runVerb(t, f, "--agent", "claude")
	if code != cli.ExitOK {
		t.Fatalf("exit = %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	for _, want := range []string{
		"» round 1/2: claude -p --output-format json --disallowedTools=Bash,PowerShell,LSP,WebFetch,WebSearch --setting-sources=user --strict-mcp-config --permission-mode default --allowedTools=Edit(./.verdict/state/local-work/**/*.json) <prompt>", "» wrote .verdict/state/local-work/review.json",
		"» recorded .verdict/state/local-work/launcher.json",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout does not carry %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(f.dir, ".run.out")); err != nil {
		t.Errorf("the child's output log is missing: %v", err)
	}
	rec := launcherRecord(t, f.dir)
	assertHandoffRecord(t, rec, f.bin)
	assertTimestamps(t, rec)

	seedControls(t, f)
	rec2, out2, diag2 := testRunner()
	rec2.Cmd = "record"
	rec2.Effective = cli.Defaults()
	code = record.Run(context.Background(), rec2, nil, readcommon.Request{
		Runtime: &core.Runtime{Env: map[string]string{"HOME": os.Getenv("HOME"), "XDG_CONFIG_HOME": os.Getenv("XDG_CONFIG_HOME")}},
		Repo:    "acme/app", Pr: f.slug, Root: &f.root, RepoRoot: f.root,
		Forces: &cli.GlobalForces{},
	})
	if code != cli.ExitOK {
		t.Fatalf("record on the produced review exited %d:\n%s\n%s", code, out2.String(), diag2.String())
	}
	if _, err := os.Stat(filepath.Join(f.dir, "findings.json")); err != nil {
		t.Errorf("record wrote no findings.json: %v", err)
	}
}

func seedControls(t *testing.T, f *fixture) {
	t.Helper()
	base := readcommon.BundleBase(f.dir, nil)
	if base == "" {
		t.Fatal("fixture bundle states no base SHA")
	}
	snap, ref := controls.Resolve(t.Context(), nil, &controls.Request{
		BundleDir: f.dir, BaseSHA: base, AllowHead: true, Root: f.root,
	})
	if ref != nil {
		t.Fatalf("seed controls: %v", ref)
	}
	inputs := &config.Inputs{BaseSHA: base}
	resolved, ref := config.Resolve(inputs)
	if ref != nil {
		t.Fatalf("resolve fixture config: %v", ref)
	}
	const capturedAt = "2026-11-02T12:00:00Z"
	evidence := config.Capture(inputs, resolved, nil, capturedAt)
	if err := config.WriteRunState(f.dir, &config.RunState{
		BaseSHA:      base,
		CapturedAt:   capturedAt,
		ConfigSHA256: evidence.ConfigSHA256,
		Evidence:     evidence,
		Resolved:     resolved,
		Root:         config.RootSet(inputs.Repo, base),
		Inventory:    config.InventoryHashes(snap),
	}); err != nil {
		t.Fatalf("seed run state: %v", err)
	}
}

func TestRunPrintMatchesTheRealInvocation(t *testing.T) {
	f := newFixture(t)
	argvFile := f.plant(t, "write")
	f.writeReviewSrc(t)
	args := []string{"--agent", "claude", "--", "--model", "opus"}

	printed := assertPrintTouchesNothing(t, f, args)
	code, _, errOut := runVerb(t, f, args...)
	if code != cli.ExitOK {
		t.Fatalf("run exit = %d: %s", code, errOut)
	}
	argv := readArgv(t, argvFile)
	if resolved := filepath.Join(f.bin, "claude"); argv[0] != resolved && argv[0] != "claude" {
		t.Errorf("spawned argv[0] = %q, want %q or the bare name", argv[0], resolved)
	}
	argv[0] = "claude"
	assertPrintedMatchesSpawned(t, printed, argv)
	assertArgvPrefix(t, argv, []string{
		"claude", "-p", "--output-format", "json", "--disallowedTools=Bash,PowerShell,LSP,WebFetch,WebSearch", "--setting-sources=user", "--strict-mcp-config", "--permission-mode", "default", "--allowedTools=Edit(./.verdict/state/local-work/**/*.json)",
		"--model", "opus",
	})
}

// codex leaves a git fetch running when it exits. That is no timeout: what the
// agent left behind is ended, and then its exit code and its review decide.
func TestAnAgentThatLeavesAProcessBehindHasFinished(t *testing.T) {
	// Another valid review every time: the same document with one space more.
	const rewrite = `end=""; while :; do end="$end "; printf '%s%s' "$(cat "$FAKE_REVIEW_SRC")" "$end" >"$FAKE_ARTIFACT.next" &&
		mv "$FAKE_ARTIFACT.next" "$FAKE_ARTIFACT"; sleep 0.02; done`
	for _, tc := range []leftoverCase{
		{name: "a sleeper", script: "exec sleep 60", args: []string{"--allow-unsandboxed-review"}, warned: true},
		// bwrap ends what is left by itself, sandbox-exec does not.
		{name: "a sleeper in the sandbox", script: "exec sleep 60", warned: runtime.GOOS == "darwin"},
		{name: "a writer", script: rewrite, args: []string{"--allow-unsandboxed-review"}, warned: true},
		{
			name: "a writer in a session of its own", script: "exec setsid sh -c '" + strings.ReplaceAll(rewrite, "'", `'\''`) + "'",
			args: []string{"--allow-unsandboxed-review"}, escaped: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.escaped {
				requireSetsid(t)
			}
			requireFinished(t, &tc)
		})
	}
}

type leftoverCase struct {
	name, script string
	args         []string
	// escaped leaves the process group of the agent.
	escaped bool
	warned  bool
}

func requireFinished(t *testing.T, tc *leftoverCase) {
	t.Helper()
	f := leavingFixture(t, tc.script)
	code, out, errOut := runVerb(t, f, append([]string{"--agent", "claude", "--timeout", "60"}, tc.args...)...)
	if code != cli.ExitOK || !strings.Contains(out, "timed_out=false") {
		t.Fatalf("exit = %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	if said := strings.Contains(errOut, "claude left processes running when it exited"); said != tc.warned {
		t.Errorf("warned = %v, want %v:\n%s", said, tc.warned, errOut)
	}
	requireUnchangedReview(t, f)
}

func requireSetsid(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("no setsid here")
	}
}

func leavingFixture(t *testing.T, script string) *fixture {
	t.Helper()
	f := newFixture(t)
	f.plant(t, "leave")
	f.writeReviewSrc(t)
	pidFile := filepath.Join(f.bin, "leftover.pid")
	t.Setenv("FAKE_LEFTOVER", script)
	t.Setenv("FAKE_LEFTOVER_PID", pidFile)
	t.Cleanup(func() { killLeftover(pidFile) })
	return f
}

func killLeftover(pidFile string) {
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 1 {
		_ = syscall.Kill(pid, syscall.SIGKILL) //nolint:errcheck // the run normally ended it
	}
}

func requireUnchangedReview(t *testing.T, f *fixture) {
	t.Helper()
	judged, err := os.ReadFile(filepath.Join(f.dir, "review.json"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	later, err := os.ReadFile(filepath.Join(f.dir, "review.json"))
	if err != nil || !bytes.Equal(judged, later) {
		t.Errorf("the review changed after it was judged (%v): %d bytes, then %d", err, len(judged), len(later))
	}
}

func TestRunRefusalsWithFakeBinaries(t *testing.T) {
	cases := []refusalCase{
		{
			name:    "binary not on PATH",
			before:  func(t *testing.T, f *fixture) { t.Helper(); f.pathless(t) },
			want:    "agent-missing",
			wantMsg: "is not installed",
			wantOut: 1,
		},
		{
			name:    "spawn failure",
			before:  func(t *testing.T, f *fixture) { t.Helper(); f.plantUnrunnable(t) },
			args:    []string{"--allow-unsandboxed-review"},
			want:    "agent-spawn-failed",
			wantMsg: "could not start agent",
			wantOut: 1,
		},
		{
			name:    "watchdog timeout",
			mode:    "sleep",
			before:  func(*testing.T, *fixture) {},
			args:    []string{"--timeout", "1"},
			want:    "agent-timeout",
			wantMsg: "watchdog",
			wantOut: 1,
		},
		{
			name:    "agent non-zero exit",
			mode:    "exit",
			before:  func(t *testing.T, _ *fixture) { t.Helper(); t.Setenv("FAKE_EXIT", "7") },
			want:    "agent-failed",
			wantMsg: "exited 7",
			wantOut: 7,
		},
		{
			name:    "no artifact written",
			mode:    "silent",
			before:  func(*testing.T, *fixture) {},
			want:    "no-review-artifact",
			wantMsg: "wrote no",
			wantOut: 1,
		},
		{
			name:    "artifact older than the run",
			mode:    "silent",
			want:    "stale-review-artifact",
			wantMsg: "predates this run",
			before: func(t *testing.T, f *fixture) {
				t.Helper()
				stale := filepath.Join(f.dir, "review.json")
				writeFile(t, stale, validReview)
				old := time.Now().Add(-time.Hour)
				if err := os.Chtimes(stale, old, old); err != nil {
					t.Fatal(err)
				}
			},
			wantOut: 1,
		},
	}
	for i := range cases {
		tc := &cases[i]
		t.Run(tc.name, func(t *testing.T) {
			assertFakeBinaryRefusal(t, tc)
		})
	}
}

func TestRunHintOffersAnotherAgentWhenTheAgentDeclines(t *testing.T) {
	t.Run("declines and exits non-zero", func(t *testing.T) {
		assertDeclineHint(t, "1", "claude exited 1")
	})
	t.Run("declines and exits clean", func(t *testing.T) {
		assertDeclineHint(t, "0", "claude exited 0 but wrote no")
	})
}

func assertDeclineHint(t *testing.T, exit, wantMsg string) {
	t.Helper()
	f := newFixture(t)
	f.plant(t, "exit")
	t.Setenv("FAKE_EXIT", exit)
	code, out, diag := runVerb(t, f, "--agent", "claude")
	if code != cli.ExitRefused || !strings.Contains(diag, wantMsg) {
		t.Fatalf("exit = %d, want a refusal naming %q\nstdout: %s\nstderr: %s", code, wantMsg, out, diag)
	}
	_, hint, _ := strings.Cut(diag, "\ntry: ")
	hint, _, _ = strings.Cut(hint, "\n")
	for _, want := range []string{
		"fix the invocation",
		"if the agent declined the content, re-run with another agent (--agent <name>)",
	} {
		if !strings.Contains(hint, want) {
			t.Errorf("try: line = %q, want %q", hint, want)
		}
	}
}

func TestRunUnknownAgentListsKnownNames(t *testing.T) {
	f := newFixture(t)
	code, out, _ := runVerb(t, f, "--agent", "gpt", "--json")
	if code != cli.ExitRefused {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(out, `"code": "unknown-agent"`) {
		t.Fatalf("envelope does not refuse unknown-agent:\n%s", out)
	}
	for _, name := range []string{"claude", "codex", "cursor", "opencode"} {
		if !strings.Contains(out, name) {
			t.Errorf("the refusal does not list %q:\n%s", name, out)
		}
	}
}

func TestRunJSONSuccessEnvelope(t *testing.T) {
	f := newFixture(t)
	f.plant(t, "write")
	f.writeReviewSrc(t)
	code, out, errOut := runVerb(t, f, "--agent", "claude", "--json")
	if code != cli.ExitOK {
		t.Fatalf("exit = %d: %s", code, errOut)
	}
	assertRunSuccessEnvelope(t, out)
}

type refusalCase struct {
	before  func(t *testing.T, f *fixture)
	name    string
	mode    string
	want    string
	wantMsg string
	args    []string
	wantOut int
}

func assertHandoffRecord(t *testing.T, rec map[string]any, bin string) {
	t.Helper()
	if asInt(t, rec["exit"]) != 0 || rec["artifact_fresh"] != true {
		t.Errorf("launcher.json exit/fresh = %v/%v", rec["exit"], rec["artifact_fresh"])
	}
	if rec["agent"] != "claude" || rec["binary"] != filepath.Join(bin, "claude") {
		t.Errorf("launcher.json agent/binary = %v/%v", rec["agent"], rec["binary"])
	}
	shape, isShape := rec["argv"].([]any)
	if !isShape || len(shape) == 0 || shape[len(shape)-1] != "<prompt>" {
		t.Errorf("launcher.json argv = %v, want the directive placeholder last", shape)
	}
}

func assertFakeBinaryRefusal(t *testing.T, tc *refusalCase) {
	t.Helper()
	f := newFixture(t)
	if tc.before != nil {
		tc.before(t, f)
	}
	if tc.mode != "" {
		f.plant(t, tc.mode)
	}
	args := append([]string{"--agent", "claude", "--json"}, tc.args...)
	code, out, errOut := runVerb(t, f, args...)
	if code != tc.wantOut {
		t.Fatalf("exit = %d, want %d\nstdout: %s\nstderr: %s", code, tc.wantOut, out, errOut)
	}
	assertRefusalEnvelope(t, out, tc.want, tc.wantMsg)
}

func assertRefusalEnvelope(t *testing.T, out, wantCode, wantMsg string) {
	t.Helper()
	doc, err := jq.Decode([]byte(out))
	if err != nil {
		t.Fatalf("stdout is not one envelope: %v\n%s", err, out)
	}
	env, _ := jq.AsMap(doc)
	errObj, _ := jq.AsMap(env["error"])
	if errObj["code"] != wantCode {
		t.Fatalf("error.code = %v, want %q (message: %v)", errObj["code"], wantCode, errObj["message"])
	}
	msg := jq.StrOf(errObj["message"])
	if !strings.Contains(msg, wantMsg) {
		t.Errorf("message = %q, want it to name %q", msg, wantMsg)
	}
	if !strings.Contains(msg, "try: ") {
		t.Errorf("message carries no hint: %q", msg)
	}
	if env["data"] != nil {
		t.Errorf("refusal envelope data = %v, want null", env["data"])
	}
}

func assertTimestamps(t *testing.T, rec map[string]any) {
	t.Helper()
	for _, key := range []string{"started_at", "ended_at"} {
		if rec[key] == nil || rec[key] == "" {
			t.Errorf("launcher.json has no %s", key)
		}
	}
}

func assertPrintTouchesNothing(t *testing.T, f *fixture, args []string) string {
	t.Helper()
	code, printed, _ := runVerb(t, f, append([]string{"--print"}, args...)...)
	if code != cli.ExitOK {
		t.Fatalf("--print exit = %d", code)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "launcher.json")); err == nil {
		t.Fatal("--print wrote launcher.json; it must touch nothing")
	}
	return printed
}

// assertPrintedMatchesSpawned compares what --print shows with what a launch
// ran. A launch also asks the agent for its cost, in a format no one reads.
func assertPrintedMatchesSpawned(t *testing.T, printed string, argv []string) {
	t.Helper()
	if !slices.Equal(argv[2:4], []string{"--output-format", "json"}) {
		t.Fatalf("spawned %q, want the cost asked for", argv)
	}
	argv = slices.Delete(slices.Clone(argv), 2, 4)
	if got := RenderCommand(argv) + "\n"; got != printed {
		t.Fatalf("--print differs from the real invocation:\nprinted: %q\nspawned: %q", printed, got)
	}
}

func assertRunSuccessEnvelope(t *testing.T, out string) {
	t.Helper()
	doc, err := jq.Decode([]byte(out))
	if err != nil {
		t.Fatalf("stdout is not one envelope: %v\n%s", err, out)
	}
	env, _ := jq.AsMap(doc)
	if env["verb"] != "run" || env["repo"] != "acme/app" || env["pr"] != nil {
		t.Errorf("envelope identity = %v/%v/%v", env["verb"], env["repo"], env["pr"])
	}
	if env["error"] != nil {
		t.Errorf("success envelope carries error %v", env["error"])
	}
	data, _ := jq.AsMap(env["data"])
	if data["agent"] != "claude" || data["artifact_fresh"] != true {
		t.Errorf("data = %v", data)
	}
	if !strings.HasPrefix(jq.StrOf(env["next"]), "record the review with verdict record acme/app") {
		t.Errorf("next = %v, want the local-bundle handoff", env["next"])
	}
}

func assertArgvPrefix(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want)+1 {
		t.Fatalf("argv = %q, want %q plus the directive", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("argv[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestRunAgyWarnsOnStderrAtLaunch(t *testing.T) {
	const wantLine = "warn: --allow-shell: agent 'agy' has all its own tools, and can write its whole review copy\n" +
		"warn: --allow-unsandboxed-review: agy reviews without verdict's OS sandbox — a " +
		"prompt-injected diff can make it write anywhere you can, so also run commands, and read your credentials (~/.ssh, ~/.aws, " +
		"gh tokens) into review text verdict may post\n" +
		"warn: agy print mode (-p) soft-denies file edits outside trusted workspaces, " +
		"and a review runs in a fresh copy outside them, " +
		"so review.json may never be written; review with claude instead, or opt into a trade-off the manual names " +
		"(a global agy write rule, or -- --dangerously-skip-permissions, your approval bypass)\n"

	f := newFixture(t)
	f.writeReviewSrc(t)
	f.plantAs(t, "agy", "write")

	code, _, printDiag := runVerb(t, f, "--agent", "agy", "--allow-unsandboxed-review", "--print")
	if code != cli.ExitOK {
		t.Fatalf("--print exit = %d, want 0", code)
	}
	if printDiag != "" {
		t.Errorf("--print stderr = %q, want empty", printDiag)
	}

	code, out, diag := runVerb(t, f, "--agent", "agy", "--allow-shell", "--allow-unsandboxed-review", "--rounds", "1")
	if code != cli.ExitOK {
		t.Fatalf("run exit = %d, want 0\nstdout: %s\nstderr: %s", code, out, diag)
	}
	if diag != wantLine {
		t.Errorf("stderr = %q, want %q", diag, wantLine)
	}
}

func TestRunMissingArtifactPermissionHint(t *testing.T) {
	t.Run("no pass-through", func(t *testing.T) { checkMissingArtifactHint(t, nil, true) })
	t.Run("operator arguments", func(t *testing.T) { checkMissingArtifactHint(t, []string{"--", "--model", "small"}, false) })
}

func TestRunPermissionHintKeepsTheOptIns(t *testing.T) {
	f := newFixture(t)
	f.plantAs(t, "codex", "silent")
	code, out, diag := runVerb(t, f, "--agent", "codex", "--rounds", "1", "--allow-agent-tooling",
		"--allow-agent-shell", "--allow-unsandboxed-review")
	if code != 1 {
		t.Fatalf("exit = %d: %s %s", code, out, diag)
	}
	want := "--agent codex --finders 1 --allow-agent-tooling --allow-agent-shell --allow-unsandboxed-review " +
		"-- --sandbox workspace-write"
	if !strings.Contains(diag, want) {
		t.Fatalf("the re-run hint drops an opt-in: %s", diag)
	}
}

func checkMissingArtifactHint(t *testing.T, pass []string, want bool) {
	t.Helper()
	f := newFixture(t)
	f.plantAs(t, "codex", "silent")
	args := append([]string{"--agent", "codex", "--rounds", "1", "--allow-agent-shell", "--allow-unsandboxed-review"},
		pass...)
	code, out, diag := runVerb(t, f, args...)
	if code != 1 {
		t.Fatalf("exit = %d: %s %s", code, out, diag)
	}
	hint := "--agent codex --finders 1 --allow-agent-shell --allow-unsandboxed-review -- --sandbox workspace-write"
	if got := strings.Contains(diag, hint); got != want {
		t.Fatalf("permission hint present = %v, want %v: %s", got, want, diag)
	}
}

func TestRunAgentFailureCarriesTheAgentsOwnError(t *testing.T) {
	f := newFixture(t)
	f.plantAs(t, "claude", "exit")
	t.Setenv("FAKE_EXIT", "3")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-testkey-0123456789")
	code, out, diag := runVerb(t, f, "--agent", "claude", "--rounds", "1")
	if code != 3 {
		t.Fatalf("exit = %d, want the agent's 3: %s %s", code, out, diag)
	}
	if !strings.Contains(diag, "exited 3") || !strings.Contains(diag, "the model refused the request") {
		t.Fatalf("refusal hides the agent's output: %s", diag)
	}
	if strings.Contains(diag, "sk-ant-testkey-0123456789") {
		t.Fatalf("refusal leaks the key: %s", diag)
	}
}

func TestRunTwoFinderMissingReviewOffersNoBroadClaudeHint(t *testing.T) {
	f := newFixture(t)
	f.plantAs(t, "claude", "silent")
	seedControls(t, f)
	writeFile(t, filepath.Join(f.dir, "PR.json"), `{"headRefOid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`)
	writeFile(t, filepath.Join(f.dir, "procedure.md"), "authoritative procedure")
	code, out, diag := runVerb(t, f, "--finders", "2", "--agent", "claude", "--rounds", "1")
	if code != 1 {
		t.Fatalf("exit = %d: %s %s", code, out, diag)
	}
	if strings.Contains(diag, "review-insufficient") || !strings.Contains(diag, "wrote no") ||
		strings.Contains(diag, "acceptEdits") {
		t.Fatalf("diagnostic lost the cause or suggests the broad edit grant: %s", diag)
	}
}
