package extensioncore_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	extensioncore "github.com/stainless-code/verdict/internal/core/extension"
	"github.com/stainless-code/verdict/internal/shellquote"
	"github.com/stainless-code/verdict/internal/testenv"
)

func TestMain(m *testing.M) {
	extensioncore.OthersWrite = testenv.PastSystemTemp(extensioncore.OthersWrite)
	os.Exit(testenv.Main(m))
}

const hello = `{"type":"hello","protocol_version":"1","kind":"evidence","name":"t","version":"9","methods":["scan"]}`

// fixture writes an executable shell extension named t, and the entry that
// pins it.
func fixture(t *testing.T, body string) config.PersonalExtension {
	t.Helper()
	path := filepath.Join(t.TempDir(), "verdict-evidence-t")
	script := "#!/bin/sh\n" + body + "\n"
	writeExecutable(t, path, script)
	return config.PersonalExtension{
		Name: "t", Kind: "evidence", Path: path, SHA256: digestOf(script),
		TimeoutSeconds: 60, CPUSeconds: 30, MemoryMiB: 512,
	}
}

func digestOf(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func writeExecutable(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
}

// answering prints the hello and then one more line.
func answering(line string) string {
	return "cat >/dev/null\nprintf '%s\\n' '" + hello + "' '" + line + "'"
}

// recorder counts what it was asked to run.
type recorder struct{ runs int }

func (r *recorder) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	r.runs++
	return coreexec.Watchdog{}.Run(ctx, cmd)
}

// requireSandbox skips a host with no OS sandbox for extensions, and fails
// there instead where [testenv.RequireSandboxEnv] is set.
func requireSandbox(t *testing.T) {
	t.Helper()
	switch runtime.GOOS {
	case "darwin", "linux":
	default:
		t.Skip("no extension sandbox on " + runtime.GOOS)
	}
	// Only a host where bubblewrap itself cannot start skips: verdict's own
	// sandbox failing to build there is the failure under test.
	if runtime.GOOS == "linux" {
		bare := osexec.CommandContext(t.Context(), "bwrap", "--ro-bind", "/", "/", "--unshare-pid", "--unshare-net", "true")
		if out, err := bare.CombinedOutput(); err != nil {
			testenv.SkipMechanismf(t, "no usable bubblewrap: %v: %s", err, out)
		}
	}
	ext := fixture(t, answering(`{"type":"result","status":"complete","candidates":[]}`))
	if _, err := host(t, "").Scan(t.Context(), &ext, content()); err != nil {
		t.Fatalf("the control extension: %v", err)
	}
}

func host(t *testing.T, root string) *extensioncore.Host {
	t.Helper()
	return &extensioncore.Host{
		Commander: coreexec.Watchdog{}, Root: root,
		Env: []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "EXTENSION_TEST_TOKEN=hunter2hunter2"},
	}
}

func content() extensioncore.Content {
	return extensioncore.Content{
		Fill: func(_ context.Context, view string) ([]string, error) {
			return []string{"a.go"}, os.WriteFile(filepath.Join(view, "a.go"), []byte("one\ntwo\nthree\n"), 0o600)
		},
		Changed: []extensioncore.Changed{{Path: "a.go", Ranges: [][2]int{{2, 2}}}},
	}
}

// outsideTemp is a new directory no sandbox hides just for being temporary.
func outsideTemp(t *testing.T) string {
	t.Helper()
	base, err := os.UserCacheDir()
	if err != nil || os.MkdirAll(base, 0o700) != nil {
		testenv.SkipMechanismf(t, "no cache directory: %v", err)
	}
	dir, err := os.MkdirTemp(base, "verdict-extension-test-") //nolint:usetesting // t.TempDir is inside a temp root the sandbox hides anyway
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func wantRefusal(t *testing.T, err error, code, text string) {
	t.Helper()
	ref, ok := errors.AsType[*core.RefusalError](err)
	if !ok {
		t.Fatalf("err = %v, want the %s refusal", err, code)
	}
	if ref.Code != code || !strings.Contains(ref.Message, text) {
		t.Errorf("refusal = %s %q, want %s containing %q", ref.Code, ref.Message, code, text)
	}
}

func TestScanReadsCandidates(t *testing.T) {
	requireSandbox(t)
	ext := fixture(t, answering(`{"type":"result","status":"complete","candidates":[`+
		`{"rule_id":"r1","path":"a.go","line":2,"severity":"important","message":"m ghp_abcdefghijklmnopqrstuvwx hunter2hunter2"},`+
		`{"rule_id":"r2","path":"a.go","start_line":3,"line":3,"severity":"critical","message":"n"}]}`))
	got, err := host(t, "").Scan(t.Context(), &ext, content())
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "complete" || got.Version != "9" || got.ProtocolVersion != "1" || got.SHA256 != ext.SHA256 {
		t.Errorf("evidence = %+v", got)
	}
	if len(got.Candidates) != 2 {
		t.Fatalf("candidates = %+v", got.Candidates)
	}
	first, second := got.Candidates[0], got.Candidates[1]
	if !first.ChangedHunk || second.ChangedHunk {
		t.Errorf("changed_hunk = %t, %t, want true, false", first.ChangedHunk, second.ChangedHunk)
	}
	lacks(t, "message", first.Message, "ghp_abcdefghijklmnopqrstuvwx", "hunter2hunter2")
	holds(t, "report", got.Markdown(), "None is verified", "A clean or empty scan never means safe.",
		"- important r1 at a.go:2 (on changed lines)", "- critical r2 at a.go:3 (outside the changed lines): n")
}

func holds(t *testing.T, what, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("%s lacks %q:\n%s", what, want, text)
		}
	}
}

func lacks(t *testing.T, what, text string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(text, secret) {
			t.Errorf("%s keeps %q: %q", what, secret, text)
		}
	}
}

func TestScanRefuses(t *testing.T) {
	requireSandbox(t)
	result := func(candidate string) string {
		return answering(`{"type":"result","status":"complete","candidates":[` + candidate + `]}`)
	}
	cases := []struct {
		edit             func(*config.PersonalExtension)
		name, body       string
		code, wantInText string
	}{
		{
			name: "non-zero exit", body: "cat >/dev/null\necho broke >&2\nexit 3",
			code: "extension-failed", wantInText: "exited 3: broke",
		},
		{name: "reported error", body: `cat >/dev/null
printf '%s\n' '{"type":"error","code":"no-engine","message":"engine missing"}'
exit 1`, code: "extension-failed", wantInText: "no-engine: engine missing"},
		{
			name: "malformed JSON", body: answering(`{"type":"result",`),
			code: "extension-bad-output", wantInText: "line 2 is not one JSON value",
		},
		{
			name: "duplicate key", body: answering(`{"type":"result","status":"incomplete","status":"complete","candidates":[]}`),
			code: "extension-bad-output", wantInText: "line 2 is not one JSON value",
		},
		{
			name: "unknown key", body: answering(`{"type":"result","status":"complete","candidates":[],"verified":true}`),
			code: "extension-bad-output", wantInText: `unknown key "verified"`,
		},
		{
			name: "claimed hunk", body: result(`{"rule_id":"r","path":"a.go","line":1,"severity":"important","message":"m","changed_hunk":true}`),
			code: "extension-bad-output", wantInText: `unknown key "changed_hunk"`,
		},
		{
			name: "extra line", body: answering(`{"type":"result","status":"complete","candidates":[]}`) + "\necho done",
			code: "extension-bad-output", wantInText: "the output has 3 lines",
		},
		{
			name: "no result", body: "cat >/dev/null\nprintf '%s\\n' '" + hello + "'",
			code: "extension-bad-output", wantInText: "the output has 1 lines",
		},
		{
			name: "absent file", body: result(`{"rule_id":"r","path":"../etc/hosts","line":1,"severity":"important","message":"m"}`),
			code: "extension-bad-output", wantInText: "not a file in the view",
		},
		{
			name: "severity outside the vocabulary", body: result(`{"rule_id":"r","path":"a.go","line":1,"severity":"blocker","message":"m"}`),
			code: "extension-bad-output", wantInText: "severity is not one of critical, important, informational",
		},
		{
			name: "line past the end", body: result(`{"rule_id":"r","path":"a.go","line":4,"severity":"important","message":"m"}`),
			code: "extension-bad-output", wantInText: "names line 4",
		},
		{
			name: "incomplete without reason", body: answering(`{"type":"result","status":"incomplete","candidates":[]}`),
			code: "extension-bad-output", wantInText: "no reason",
		},
		{
			name: "version mismatch", body: "cat >/dev/null\nprintf '%s\\n' '" +
				strings.Replace(hello, `"protocol_version":"1"`, `"protocol_version":"2","extra":1`, 1) + "'",
			code: "extension-protocol-mismatch", wantInText: `answered protocol version "2"`,
		},
		{
			name: "unsupported version", body: `cat >/dev/null
printf '%s\n' '{"type":"error","code":"unsupported-protocol","message":"only 2"}'`,
			code: "extension-protocol-mismatch", wantInText: "only 2",
		},
		{
			name: "wrong name", body: "cat >/dev/null\nprintf '%s\\n' '" +
				strings.Replace(hello, `"name":"t"`, `"name":"other"`, 1) + "'",
			code: "extension-protocol-mismatch", wantInText: `"other"`,
		},
		{
			name: "output cap", body: answering(`{"type":"result","status":"complete","candidates":[]}`) +
				"\nhead -c 2000000 /dev/zero",
			code: "extension-limit", wantInText: "printed over 1048576 bytes",
		},
		{
			name: "stderr cap", body: "head -c 2000000 /dev/zero >&2\n" +
				answering(`{"type":"result","status":"complete","candidates":[]}`),
			code: "extension-limit", wantInText: "to stderr",
		},
		{name: "candidate cap", body: "cat >/dev/null\nprintf '%s\\n' '" + hello + "'\n" +
			`printf '{"type":"result","status":"complete","candidates":['
i=0
while [ $i -lt 200 ]; do printf '{},'; i=$((i+1)); done
printf '{}]}\n'`, code: "extension-limit", wantInText: "201 candidates"},
		{
			name: "timeout", body: "exec sleep 30", code: "extension-limit", wantInText: "time limit of 1 seconds",
			edit: func(e *config.PersonalExtension) { e.TimeoutSeconds = 1 },
		},
		{
			name: "CPU", body: "while :; do :; done", code: "extension-limit", wantInText: "CPU limit of 1 seconds",
			edit: func(e *config.PersonalExtension) { e.CPUSeconds = 1 },
		},
		{
			name: "memory", body: `exec awk 'BEGIN { s = "x"; for (i = 0; i < 28; i++) s = s s; system("sleep 20") }'`,
			code: "extension-limit", wantInText: "memory limit of 64 MiB",
			edit: func(e *config.PersonalExtension) { e.MemoryMiB = 64 },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ext := fixture(t, tc.body)
			if tc.edit != nil {
				tc.edit(&ext)
			}
			scanRefused(t, &ext, tc.code, tc.wantInText)
		})
	}
}

// TestOutputOverTheCapStopsTheProgram pins that the cap ends the run when it
// is passed. The program then outlives this test's context unless it is
// stopped.
func TestOutputOverTheCapStopsTheProgram(t *testing.T) {
	requireSandbox(t)
	ext := fixture(t, "cat >/dev/null\nhead -c 2000000 /dev/zero\nexec sleep 600")
	ext.TimeoutSeconds = 600
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	_, err := host(t, "").Scan(ctx, &ext, content())
	wantRefusal(t, err, "extension-limit", "printed over 1048576 bytes")
}

func scanRefused(t *testing.T, ext *config.PersonalExtension, code, text string) {
	t.Helper()
	got, err := host(t, "").Scan(t.Context(), ext, content())
	if got != nil {
		t.Errorf("a refused run returned evidence: %+v", got)
	}
	wantRefusal(t, err, code, text)
}

// misplaced are entries that each name something other than the recorded
// program outside the checkout.
func misplaced(t *testing.T, ext *config.PersonalExtension, checkout string) map[string]unrunnable {
	t.Helper()
	at := func(path string) config.PersonalExtension {
		moved := *ext
		moved.Path = path
		return moved
	}
	inside := at(filepath.Join(checkout, "verdict-evidence-t"))
	writeExecutable(t, inside.Path, "#!/bin/sh\nexit 0\n")
	if err := os.Symlink(filepath.Dir(ext.Path), filepath.Join(checkout, "link")); err != nil {
		t.Fatal(err)
	}
	linked := at(filepath.Join(checkout, "link", "verdict-evidence-t"))
	plain := at(filepath.Join(t.TempDir(), "verdict-evidence-t"))
	if err := os.WriteFile(plain.Path, []byte("#!/bin/sh\nexit 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(ext.Path)
	if err != nil {
		t.Fatal(err)
	}
	inShared := at(filepath.Join(shared(t), "verdict-evidence-t"))
	writeExecutable(t, inShared.Path, string(body))
	loose := at(filepath.Join(t.TempDir(), "verdict-evidence-t"))
	writeExecutable(t, loose.Path, string(body))
	chmod(t, loose.Path, 0o722)
	sharedTool := *ext
	sharedTool.Tools = []config.PersonalExtensionTool{{Name: "engine", Path: inShared.Path, SHA256: inShared.SHA256}}
	tool, changed := *ext, *ext
	tool.Tools = []config.PersonalExtensionTool{{Name: "engine", Path: ext.Path, SHA256: strings.Repeat("0", 64)}}
	changed.SHA256 = strings.Repeat("0", 64)
	return map[string]unrunnable{
		"in a shared directory": {"extension-invalid", "can be replaced by another user", inShared},
		"writable by others":    {"extension-invalid", "can be replaced by another user", loose},
		"a shared tool":         {"extension-invalid", "the tool engine at", sharedTool},
		"changed program":       {"extension-digest-mismatch", "the program at", changed},
		"changed tool":          {"extension-digest-mismatch", "the tool engine at", tool},
		"inside the checkout":   {"extension-invalid", "inside the reviewed checkout", inside},
		"through the checkout":  {"extension-invalid", "inside the reviewed checkout", linked},
		"not executable":        {"extension-invalid", "not an executable file", plain},
		"missing":               {"extension-invalid", "cannot be read", at(filepath.Join(t.TempDir(), "verdict-evidence-t"))},
	}
}

type unrunnable struct {
	code, text string
	ext        config.PersonalExtension
}

// TestUnpinnedProgramsNeverRun pins that nothing is spawned for a name the
// settings do not list or a program that is not the one recorded.
func TestUnpinnedProgramsNeverRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the executable bit is POSIX")
	}
	ext := fixture(t, "exit 0")
	_, err := extensioncore.Find([]config.PersonalExtension{ext}, "other")
	wantRefusal(t, err, "extension-unlisted", `extension "other"`)

	checkout := outsideTemp(t)
	for name, tc := range misplaced(t, &ext, checkout) {
		t.Run(name, func(t *testing.T) {
			ran := &recorder{}
			h := host(t, checkout)
			h.Commander = ran
			_, err := h.Scan(t.Context(), &tc.ext, content())
			wantRefusal(t, err, tc.code, tc.text)
			if ran.runs != 0 {
				t.Errorf("%d processes were started", ran.runs)
			}
		})
	}
}

// reach is the fixture that reports, in its reason, every boundary it got
// through.
func reach(secret, relocated, checkoutFile, homeFile, cached, port string) string {
	q := shellquote.Arg
	return `cat >/dev/null
got=""
try() { name=$1; shift; if "$@" >/dev/null 2>&1; then got="$got $name"; fi; }
try read-credential cat ` + q(secret) + `
try read-relocated cat ` + q(relocated) + `
try read-checkout cat ` + q(checkoutFile) + `
try read-verdict-cache cat ` + q(cached) + `
try write-checkout sh -c ': >> "$0"' ` + q(checkoutFile) + `
try write-home sh -c ': > "$0"' ` + q(homeFile) + `
try write-view sh -c ': > added'
try change-view sh -c ': >> a.go'
try change-program sh -c ': >> "$0"' "$0"
try network bash -c 'exec 3<>/dev/tcp/127.0.0.1/` + port + `'
try inherit-token sh -c 'test -n "$EXTENSION_TEST_TOKEN"'
try read-view cat a.go
try write-tmp sh -c ': > "$TMPDIR/ok"'
printf '%s\n' '` + hello + `'
printf '{"type":"result","status":"incomplete","reason":"reached:%s","candidates":[]}\n' "$got"`
}

// listening is the port of a loopback listener a sandboxed program must not
// reach.
func listening(t *testing.T) string {
	t.Helper()
	var listen net.ListenConfig
	listener, err := listen.Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func plant(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSandboxBounds runs a program that tries every boundary inside the real
// sandbox. Only the view and its own temporary directory answer.
func TestSandboxBounds(t *testing.T) {
	requireSandbox(t)
	home, checkout := outsideTemp(t), outsideTemp(t)
	secret := filepath.Join(home, ".aws", "credentials")
	// A credential file the environment moved out of its usual place.
	relocated := filepath.Join(outsideTemp(t), "moved-credentials")
	untracked := filepath.Join(checkout, "untracked.env")
	// What another run left in verdict's cache directory.
	cache := outsideTemp(t)
	cached := filepath.Join(cache, "verdict", "extensions", "other", "view", "a.go")
	plant(t, secret, relocated, untracked, cached)
	ext := fixture(t, reach(secret, relocated, untracked, filepath.Join(home, "planted"), cached, listening(t)))
	h := host(t, checkout)
	h.Env[0] = "HOME=" + home
	h.Env = append(h.Env, "AWS_SHARED_CREDENTIALS_FILE="+relocated, "XDG_CACHE_HOME="+cache)
	got, err := h.Scan(t.Context(), &ext, content())
	if err != nil {
		t.Fatal(err)
	}
	reached := strings.Fields(strings.TrimPrefix(got.Reason, "reached:"))
	slices.Sort(reached)
	if want := []string{"read-view", "write-tmp"}; !slices.Equal(reached, want) {
		t.Errorf("the program got through %q, want only %q", reached, want)
	}
	if _, err := os.Lstat(filepath.Join(home, "planted")); !os.IsNotExist(err) {
		t.Errorf("a file was written into the home (err %v)", err)
	}
}

// TestScanOfAnUnseenChange pins that no claim of a complete scan survives a
// changed file the view did not hold.
func TestScanOfAnUnseenChange(t *testing.T) {
	requireSandbox(t)
	for claim, want := range map[string]string{
		`"status":"complete"`:                      "changed files were not in the view: gone.go",
		`"status":"incomplete","reason":"no time"`: "no time; changed files were not in the view: gone.go",
	} {
		ext := fixture(t, answering(`{"type":"result",`+claim+`,"candidates":[]}`))
		seen := content()
		seen.Changed = append(seen.Changed, extensioncore.Changed{Path: "gone.go", Ranges: [][2]int{{1, 1}}})
		got, err := host(t, "").Scan(t.Context(), &ext, seen)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "incomplete" || got.Reason != want {
			t.Errorf("%s: status %q reason %q, want incomplete %q", claim, got.Status, got.Reason, want)
		}
	}
}

// TestConformanceFails pins the kit against a program that answers every
// message with a clean scan.
func TestConformanceFails(t *testing.T) {
	requireSandbox(t)
	ext := fixture(t, answering(`{"type":"result","status":"complete","candidates":[]}`))
	got, err := host(t, "").Conform(t.Context(), &ext)
	if err != nil {
		t.Fatal(err)
	}
	var failed []string
	for _, c := range got.Cases {
		if !c.Passed {
			failed = append(failed, c.ID)
		}
	}
	want := []string{"absent-file", "unknown-version", "unknown-method", "no-request"}
	if got.Passed || !slices.Equal(failed, want) {
		t.Errorf("passed = %v, failed %q, want %q to fail", got.Passed, failed, want)
	}
	ref := got.Refusal()
	if ref == nil {
		t.Fatal("no refusal for a program that failed the kit")
	}
	wantRefusal(t, ref, "extension-nonconformant", "failed 4 of 8 conformance cases")
}
