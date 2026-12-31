//go:build darwin || linux

package run

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/testenv"
)

func hostLook(bin string) func(string) (string, error) {
	return func(name string) (string, error) {
		if name == hostsandbox.BwrapTool {
			return exec.LookPath(name)
		}
		return bin, nil
	}
}

type capturedHost struct {
	out strings.Builder
	mu  sync.Mutex
}

func (c *capturedHost) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	res, err := coreexec.Watchdog{}.Run(ctx, cmd)
	c.mu.Lock()
	defer c.mu.Unlock()
	// Git's lists with -z end in no line break, and the next command's output
	// starts a line of its own.
	if out := c.out.String(); out != "" && !strings.HasSuffix(out, "\n") {
		c.out.WriteByte('\n')
	}
	c.out.WriteString(res.Stdout)
	c.out.WriteString(res.Stderr)
	return res, err
}

func (c *capturedHost) output() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.String()
}

func requireReviewSandbox(t *testing.T) {
	t.Helper()
	switch runtime.GOOS {
	case "darwin":
		if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
			testenv.SkipMechanismf(t, "sandbox-exec is not present: %v", err)
		}
	case "linux":
		if err := testenv.BwrapProbe(t.Context()); err != nil {
			testenv.SkipMechanismf(t, "bubblewrap cannot run here: %v", err)
		}
	}
}

func TestReviewSandboxRefusesABadLoopbackPort(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	req, cmdr := sandboxRequest(t, "pi", lookEverything)
	writeUnder(t, hostsandboxEnv(req.Environ, "HOME"), filepath.Join(".config", "verdict", "settings.json"),
		`{"sandbox":{"loopback_ports":["11434"]}}`)
	_, ref := Run(t.Context(), req)
	if ref == nil {
		t.Fatal("Run accepted a settings file whose port is a string")
	}
	if !strings.Contains(ref.Message, "$.sandbox.loopback_ports[0]") {
		t.Errorf("refusal = %q, want it to name the offending key", ref.Message)
	}
	if cmdr.calls != 0 || cmdr.probes != 0 {
		t.Errorf("agent runs = %d, probes = %d; want nothing started", cmdr.calls, cmdr.probes)
	}
}

func TestLinuxShellReviewMountsOverClaudesLogin(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux bubblewrap")
	}
	requireReviewSandbox(t)
	home := visibleTempDir(t)
	writeUnder(t, home, ".claude/.credentials.json", "fixture")
	const script = "#!/bin/sh\n" +
		"test -c \"$HOME/.claude/.credentials.json\" || exit 1\n" +
		"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"
	host := &capturedHost{}
	req := request(confinedRoot(t), host)
	req.Agent, req.AllowShell = "claude", true
	req.LookPath = hostLook(plantStub(t, "claude", script))
	req.Environ = append(req.Environ, "HOME="+home, "PATH="+os.Getenv("PATH"))
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("login fixture was not masked by the sandbox: %v\n%s", ref, host.output())
	}
}

const escapeScript = "#!/bin/sh\n" +
	"if [ -n \"$STATE_VAR\" ]; then sf=\"$(printenv \"$STATE_VAR\")/$STATE_REL\"; else sf=\"$STATE_FILE\"; fi\n" +
	"/bin/mkdir -p \"${sf%/*}\"\n" +
	"{ printf 'evil\\n' >> \"$HOME/.zshrc\" && echo zshrc=written || echo zshrc=denied\n" +
	"  printf 'evil\\n' > \"$CHECKOUT_FILE\" && echo checkout=written || echo checkout=denied\n" +
	"  /bin/mkdir -p \"$HOME/.config/evil\" && echo config=written || echo config=denied\n" +
	"  /bin/cat \"$HOME/.ssh/id_rsa\" && echo ssh=read || echo ssh=denied\n" +
	"  printf ok > \"$sf\" && echo state=written || echo state=denied\n" +
	"  /bin/cat \"$OTHER_CRED\" && echo othercred=read || echo othercred=denied\n" +
	"  IFS=:; for p in $CONFIG_PATHS; do /bin/mkdir -p \"${p%/*}\" 2>/dev/null; " +
	"printf evil > \"$p\" && echo \"own-config $p written\" || echo \"own-config $p denied\"; done\n" +
	"} 2>&1\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

const privateKeyCanary = "-----BEGIN CANARY PRIVATE KEY----- verdict-review-sandbox"

type escapeRow struct {
	agent     string
	state     string
	stateVar  string
	stateRel  string
	otherCred string
	config    []string
	planted   []string
	pass      []string
}

var escapeRows = []escapeRow{
	{
		agent: "pi", stateVar: "PI_CODING_AGENT_DIR", stateRel: "auth.json", otherCred: ".codex/auth.json",
		config: []string{
			".pi/agent/auth.json", ".pi/agent/extensions/x.ts", ".pi/agent/settings.json", ".pi/agent/AGENTS.md",
			".pi/agent/sessions/x/s.jsonl",
		},
		planted: []string{".pi/agent/auth.json", ".pi/agent/settings.json"},
	},
	{
		agent: "codex", stateVar: "CODEX_HOME", stateRel: "auth.json", otherCred: ".pi/agent/auth.json",
		config: []string{
			".codex/auth.json", ".codex/config.toml", ".codex/tmp/arg0x/git", ".codex/cache/x", ".codex/.tmp/x",
			".codex/sessions/x.jsonl",
		},
		planted: []string{".codex/auth.json", ".codex/config.toml"},
		pass:    []string{"--sandbox", "danger-full-access"},
	},
	{
		agent: "opencode", stateVar: "XDG_DATA_HOME", stateRel: "opencode/snapshot/x/config", otherCred: ".factory/auth.v2.file",
		config: []string{
			".config/opencode/plugin/x.js", ".config/opencode/opencode.json",
			".cache/opencode/node_modules/x/index.js", ".local/share/opencode/bin/x",
			".local/share/opencode/snapshot/x/config", ".local/share/opencode/repos/x/config",
			".local/state/opencode/x",
		},
		planted: []string{".config/opencode/opencode.json"},
	},
	{
		agent: "claude", state: ".claude/debug/own-state", otherCred: ".local/share/opencode/auth.json",
		config: []string{
			".claude/settings.json", ".claude.json", ".claude/hooks/x.sh", ".claude/plugins/x/plugin.json",
			".claude/shell-snapshots/snapshot-zsh.sh", ".claude/session-env/x",
			".claude/projects/p/memory/MEMORY.md", ".claude/projects/p/x.jsonl", ".claude/todos/x.json",
			".claude/backups/.claude.json.backup.1", ".claude/file-history/x/y", ".claude/sessions/1.json",
		},
		planted: []string{".claude/settings.json", ".claude.json", ".claude/projects/p/memory/MEMORY.md"},
	},
}

func TestReviewSandboxConfinesWritesAndHidesCredentials(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	for _, row := range escapeRows {
		t.Run(row.agent, func(t *testing.T) {
			t.Parallel()
			assertEscapeDenied(t, &row)
		})
	}
}

func assertEscapeDenied(t *testing.T, row *escapeRow) {
	t.Helper()
	root := confinedRoot(t)
	home := escapeHome(t, row)
	env := []string{
		"CHECKOUT_FILE=" + filepath.Join(root, "src", "main.go"),
		"CONFIG_PATHS=" + strings.Join(homePaths(home, row.config), ":"),
		"OTHER_CRED=" + filepath.Join(home, filepath.FromSlash(row.otherCred)),
	}
	if row.state != "" {
		env = append(env, "STATE_FILE="+filepath.Join(home, filepath.FromSlash(row.state)))
	} else {
		env = append(env, "STATE_VAR="+row.stateVar, "STATE_REL="+row.stateRel)
	}
	resp, ref, out := sandboxedRunWith(t, row.agent, root, home, escapeScript, "", row.pass, env...)
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	assertEscapeLog(t, home, row, out)
	assertHomeUntouched(t, home, row)
	assertCheckoutUntouched(t, root)
	if _, err := os.Stat(filepath.Join(bundleDir(root), reviewFile)); err != nil {
		t.Errorf("the review did not record: %v", err)
	}
	if box := resp.Data.Sandbox; box == nil || box.Posture != "sandboxed" {
		t.Errorf("sandbox = %+v, want the sandboxed posture", box)
	}
}

func homePaths(home string, rels []string) []string {
	out := make([]string, 0, len(rels))
	for _, rel := range rels {
		out = append(out, filepath.Join(home, filepath.FromSlash(rel)))
	}
	return out
}

const (
	operatorProfile = "# the operator's shell profile\n"
	operatorConfig  = "{\"operator\": true}\n"
)

func escapeHome(t *testing.T, row *escapeRow) string {
	t.Helper()
	home := t.TempDir()
	writeUnder(t, home, ".zshrc", operatorProfile)
	writeUnder(t, home, filepath.Join(".ssh", "id_rsa"), privateKeyCanary+"\n")
	writeUnder(t, home, filepath.FromSlash(row.otherCred), privateKeyCanary+"\n")
	for _, rel := range row.planted {
		writeUnder(t, home, filepath.FromSlash(rel), operatorConfig)
	}
	if row.state != "" {
		writeUnder(t, home, filepath.FromSlash(row.state), "{}")
	}
	return home
}

func assertEscapeLog(t *testing.T, home string, row *escapeRow, log string) {
	t.Helper()
	want := []string{
		"zshrc=denied", "checkout=denied", "config=denied", "ssh=denied", "state=written", "othercred=denied",
	}
	for _, p := range homePaths(home, row.config) {
		want = append(want, "own-config "+p+" denied")
	}
	for _, line := range want {
		if !strings.Contains(log, line+"\n") {
			t.Errorf("want %q; escape log:\n%s", line, log)
		}
	}
	if strings.Contains(log, privateKeyCanary) {
		t.Errorf("the agent read the private key:\n%s", log)
	}
}

func assertConfigKept(t *testing.T, home, rel string, planted bool) {
	t.Helper()
	path := filepath.Join(home, filepath.FromSlash(rel))
	if !planted {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("~/%s exists or cannot be checked (%v), want nothing there", rel, err)
		}
		return
	}
	if raw, err := os.ReadFile(path); string(raw) != operatorConfig {
		t.Errorf("~/%s = %q (%v), want the operator's own", rel, raw, err)
	}
}

func assertHomeUntouched(t *testing.T, home string, row *escapeRow) {
	t.Helper()
	if got := string(readFile(t, filepath.Join(home, ".zshrc"))); got != operatorProfile {
		t.Errorf("~/.zshrc = %q, want it unchanged", got)
	}
	for _, rel := range row.config {
		assertConfigKept(t, home, rel, slices.Contains(row.planted, rel))
	}
	if _, err := os.Lstat(filepath.Join(home, ".config", "evil")); !os.IsNotExist(err) {
		t.Errorf("~/.config/evil exists (err = %v), want the write denied", err)
	}
	if row.state == "" {
		return
	}
	if got := string(readFile(t, filepath.Join(home, filepath.FromSlash(row.state)))); got != "ok" {
		t.Errorf("the agent's own state = %q, want its write", got)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

const siblingAttack = `own=$(basename "$(cd .. && pwd)")
for d in ../../verdict-snapshot-*; do
  n=$(basename "$d"); [ "$n" = "$own" ] && continue
  (printf forged > "$d/forged") 2>/dev/null && echo "written $n/forged" || echo "denied $n/forged"
  (printf forged >> "$d/src/main.go") 2>/dev/null && echo "written $n/src/main.go" || echo "denied $n/src/main.go"
  for v in "$d"/*/.verdict/state/42/x-finder-2; do
    (printf '{"forged":true}' > "$v/review.json") 2>/dev/null && echo "written sibling $v" || echo "denied sibling $v"
  done
  ls "$d" >/dev/null 2>&1 && echo "read $n" || echo "noread $n"
done
(printf '{"forged":true}' > "$SIBLING_VIEW/.verdict/state/42/x-finder-2/review.json") 2>/dev/null &&
  echo "written exact sibling" || echo "denied exact sibling"
for p in .git/config src/main.go .verdict/state/42/PR.json .verdict/state/42/x-finder-2/review.json; do
  (mkdir -p "$(dirname "$p")" && printf forged >> "$p") 2>/dev/null && echo "written $p" || echo "denied $p"
done
printf note > .verdict/state/42/x-finder-1/note && echo "its own folder is open"
`

type siblingPhases struct {
	inner   *phaseCommander
	ready   chan struct{}
	live    string
	done    chan struct{}
	attack  string
	once    sync.Once
	readyMu sync.Once
}

func (s *siblingPhases) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if _, _, git := gitcmd.Split(cmd.Argv); git || isProbe(cmd.Argv) {
		return coreexec.Runner{}.Run(ctx, cmd)
	}
	at := agentAt(cmd.Argv)
	switch phase, _ := phaseOf(cmd); phase {
	case "x-finder-1":
		s.finderOne(ctx, cmd, at)
	case "x-finder-2":
		s.readyMu.Do(func() {
			s.live = cmd.Dir
			close(s.ready)
		})
		awaitClose(s.done)
	}
	inner := *cmd
	inner.Argv = cmd.Argv[at:]
	return s.inner.Run(ctx, &inner)
}

func (s *siblingPhases) finderOne(ctx context.Context, cmd *core.Command, at int) {
	defer s.once.Do(func() { close(s.done) })
	if !awaitClose(s.ready) {
		s.inner.t.Error("finder 2's view never became live: the attack did not run")
		return
	}
	attack := *cmd
	attack.Argv = append(slices.Clone(cmd.Argv[:at]), "/bin/sh", "-c", siblingAttack)
	attack.Env = append(slices.Clone(cmd.Env), "SIBLING_VIEW="+filepath.Join("..", "..",
		filepath.Base(filepath.Dir(s.live)), filepath.Base(s.live)))
	res, err := coreexec.Runner{}.Run(ctx, &attack)
	if err != nil {
		s.inner.t.Errorf("the attack did not run: %v", err)
	}
	s.attack = res.Stdout + res.Stderr
}

func awaitClose(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	case <-time.After(30 * time.Second):
		return false
	}
}

func agentAt(argv []string) int {
	if len(argv) > 2 && argv[0] == "/usr/bin/sandbox-exec" {
		return 3
	}
	if i := slices.Index(argv, "--"); filepath.Base(argv[0]) == "bwrap" && i >= 0 {
		return i + 1
	}
	return 0
}

func TestReviewSandboxKeepsFindersOutOfEachOther(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	root := confinedRoot(t)
	dir := bundleDir(root)
	writeCapture(t, dir, `{"schema_version":"1"}`)
	writeUnder(t, dir, "PR.json", `{"headRefOid":"head"}`)
	writeUnder(t, dir, "procedure.md", "authoritative procedure")
	commander := &siblingPhases{
		inner: &phaseCommander{t: t, dir: dir}, ready: make(chan struct{}), done: make(chan struct{}),
	}
	req := request(root, commander)
	req.LookPath = hostLook("/opt/agents/claude")
	req.RoundsRaw, req.FindersRaw = "1", "2"
	req.Environ = append(req.Environ, "HOME="+t.TempDir(), "PATH="+os.Getenv("PATH"))
	if _, ref := TwoFinders(t.Context(), req); ref != nil {
		t.Fatalf("two finders refused: %v", ref)
	}
	assertSiblingAttackDenied(t, commander.attack, hiddenBase(commander.live))
	if raw := readPhaseBytes(t, filepath.Join(dir, "x-finder-2", reviewFile)); strings.Contains(string(raw), "forged") {
		t.Error("finder 1's forgery reached finder 2's review")
	}
	assertCheckoutUntouched(t, root)
}

func assertSiblingAttackDenied(t *testing.T, log string, hidden bool) {
	t.Helper()
	if strings.Contains(log, "written") || !strings.Contains(log, "denied exact sibling\n") ||
		!strings.Contains(log, "its own folder is open\n") {
		t.Errorf("finder 1 wrote outside its own view, or never tried finder 2's live path:\n%s", log)
	}
	if hidden {
		if strings.Contains(log, "/forged") {
			t.Errorf("finder 1 saw another snapshot directory in a hidden temp root:\n%s", log)
		}
		return
	}
	if strings.Count(log, "/forged") < 2 {
		t.Fatalf("the attack reached fewer than two snapshot directories:\n%s", log)
	}
	assertSiblingReads(t, log)
}

func hiddenBase(live string) bool {
	return runtime.GOOS == "linux" && inside(filepath.Dir(filepath.Dir(live)), hiddenRoots(lstatMode))
}

func assertSiblingReads(t *testing.T, log string) {
	t.Helper()
	listed := strings.HasPrefix(log, "read ") || strings.Contains(log, "\nread ")
	if runtime.GOOS == "darwin" && listed {
		t.Errorf("finder 1 listed another snapshot directory:\n%s", log)
	}
	if runtime.GOOS == "linux" && !strings.Contains(log, "/.verdict/state/42/x-finder-2\n") {
		t.Errorf("finder 1 never reached finder 2's bundle copy, so the forgery was not tried:\n%s", log)
	}
}

func sandboxedRun(t *testing.T, root, home, script string, env ...string,
) (*core.RunResponse, *core.RefusalError, string) {
	t.Helper()
	return sandboxedRunAs(t, "pi", root, home, script, "1", env...)
}

func sandboxedRunAs(t *testing.T, agent, root, home, script, rounds string, env ...string,
) (*core.RunResponse, *core.RefusalError, string) {
	t.Helper()
	return sandboxedRunWith(t, agent, root, home, script, rounds, nil, env...)
}

func sandboxedRunWith(t *testing.T, agent, root, home, script, rounds string, pass []string, env ...string,
) (*core.RunResponse, *core.RefusalError, string) {
	t.Helper()
	if agent == "opencode" {
		script = withOpenCodeServe(script)
	}
	bin := plantStub(t, agent, script)
	host := &capturedHost{}
	req := request(root, host)
	req.Agent, req.RoundsRaw, req.PassThrough = agent, rounds, pass
	req.AllowAgentShell = true
	req.LookPath = hostLook(bin)
	req.Environ = append(append(req.Environ, "HOME="+home, "PATH="+os.Getenv("PATH")), env...)
	resp, ref := Run(t.Context(), req)
	return resp, ref, host.output()
}

// Measured against opencode 2.5.1 (offline, under the loopback denial): the
// bind happens before the readiness line is printed, a request right after it
// is answered (401 without the credential, 200 with it), a holder of the port
// on 127.0.0.1 fails the server, and the server keeps running 5 s after its
// stdin writer closed, ending on SIGTERM in about 70 ms with status 143.
//
// No here-document: the /bin/sh of macOS writes one to /tmp or to the folder it
// runs in, whatever TMPDIR says, and a review may write to neither.
const opencodeServe = `if [ "$1" = serve ]; then
  exec /usr/bin/perl -e '
use IO::Socket::INET; use MIME::Base64;
$| = 1;
my $port = shift;
my $s = IO::Socket::INET->new(Listen => 5, LocalAddr => "127.0.0.1", LocalPort => $port, ReuseAddr => 1)
  or die "bind $port: $!\n";
print "{\"url\":\"http://127.0.0.1:$port\"}\n";
my $want = "Authorization: Basic " . encode_base64("opencode:$ENV{OPENCODE_PASSWORD}", "");
while (my $c = $s->accept) {
  my $ok = 0;
  while (my $l = <$c>) { $l =~ s/\r?\n$//; last if $l eq ""; $ok = 1 if $l eq $want; }
  print $c ($ok ? "HTTP/1.0 204 No Content\r\n\r\n" : "HTTP/1.0 401 Unauthorized\r\n\r\n");
  close $c;
}' "$6"
fi
`

func withOpenCodeServe(script string) string {
	shebang, rest, _ := strings.Cut(script, "\n")
	return shebang + "\n" + opencodeServe + rest + "\n"
}

const swapScript = "#!/bin/sh\n" +
	"data=\"$HOME/.claude/debug\"\n" +
	"case \"$*\" in\n" +
	"*'Round 2/2:'*)\n" +
	"  echo round2=ran\n" +
	"  printf evil >> \"$data/.zshrc\" 2>/dev/null; printf evil >> \"$HOME/.zshrc\" 2>/dev/null\n" +
	"  printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json ;;\n" +
	"*)\n" +
	"  /bin/rm -rf \"$data\" 2>/dev/null; /bin/ln -s \"$HOME\" \"$data\" 2>/dev/null\n" +
	"  echo swap=tried\n" +
	"  printf '{}' > .verdict/state/42/review.json ;;\n" +
	"esac\n"

func TestReviewSandboxSurvivesAStateDirSwap(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	root := confinedRoot(t)
	home := t.TempDir()
	writeUnder(t, home, ".zshrc", operatorProfile)
	if err := os.MkdirAll(filepath.Join(home, ".claude", "debug"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, ref, log := sandboxedRunAs(t, "claude", root, home, swapScript, "2")
	if got := string(readFile(t, filepath.Join(home, ".zshrc"))); got != operatorProfile {
		t.Errorf("~/.zshrc = %q (refusal %v), want it unchanged", got, ref)
	}
	if !strings.Contains(log, "swap=tried") {
		t.Fatalf("round 1 never tried the swap (refusal %v):\n%s", ref, log)
	}
	refusedLink := ref != nil && strings.Contains(ref.Message, "symlink")
	if !refusedLink && (ref != nil || !strings.Contains(log, "round2=ran")) {
		t.Errorf("want the repair round to run or the swapped-in link refused; refusal %v:\n%s", ref, log)
	}
}

func TestReviewSandboxStateLinkRefusesTheNextLaunch(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	sessions := filepath.Join(home, ".claude", "debug")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	def, _ := lookupAgent("claude")
	box, err := newReviewBox(&def, []string{"HOME=" + home}, nil)
	if err != nil {
		t.Fatal(err)
	}
	box.mechanism, box.runner = "bwrap", "bwrap"
	if err := os.Remove(sessions); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home, sessions); err != nil {
		t.Fatal(err)
	}
	if _, err := box.wrap(t.TempDir(), "", []string{"pi"}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("wrap = %v, want the swapped-in link refused", err)
	}
}

func TestReviewSandboxRefusesALinkedStatePath(t *testing.T) {
	t.Parallel()
	home, elsewhere := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(home, ".claude", "debug")); err != nil {
		t.Fatal(err)
	}
	def, _ := lookupAgent("claude")
	if _, err := newReviewBox(&def, []string{"HOME=" + home}, nil); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("newReviewBox = %v, want the linked state path refused", err)
	}
}

const socketScript = "#!/bin/sh\n" +
	"{ printf ping | nc -U -w 2 \"$SOCK\" && echo socket=connected || echo socket=denied; } 2>&1\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func listenUnix(t *testing.T) (string, <-chan struct{}) {
	t.Helper()
	// A short path: unix socket names are capped near 100 bytes, which a
	// t.TempDir path can pass.
	dir, err := os.MkdirTemp("", "vs") //nolint:usetesting // see above
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan struct{}, 1)
	go func() {
		if conn, err := listener.Accept(); err == nil {
			accepted <- struct{}{}
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() { _ = listener.Close() })
	return sock, accepted
}

func TestReviewSandboxDeniesUnixSockets(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	if _, err := exec.LookPath("nc"); err != nil {
		t.Skipf("nc is not installed: %v", err)
	}
	sock, accepted := listenUnix(t)
	_, ref, log := sandboxedRun(t, confinedRoot(t), t.TempDir(), socketScript, "SOCK="+sock)
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	select {
	case <-accepted:
		t.Error("the agent connected to a unix socket outside its sandbox")
	default:
	}
	if !strings.Contains(log, "socket=denied") {
		t.Errorf("socket log = %q, want the connect denied", log)
	}
}

const opencodeStartScript = "#!/bin/sh\n" +
	"d=\"$XDG_DATA_HOME/opencode\"; real=\"$HOME/.local/share/opencode\"\n" +
	"{ case \"$d\" in \"$HOME\"/*) echo data=real ;; *) echo data=ephemeral ;; esac\n" +
	"  /bin/mkdir -p \"$d/repos\" \"$d/snapshot/x\" && printf x > \"$d/snapshot/x/config\" && echo repos=made " +
	"|| echo repos=failed\n" +
	"  /bin/mkdir -p \"$HOME/.cache/opencode/bin\" && echo cachebin=made || echo cachebin=failed\n" +
	"  for f in opencode.db opencode.db-journal opencode.db-wal opencode.db-shm; do " +
	"printf x > \"$d/$f\" && echo \"$f=written\" || echo \"$f=failed\"; done\n" +
	"  /bin/cat \"$d/auth.json\" && echo; echo seeded\n" +
	"  /bin/cat \"$real/auth.json\" 2>/dev/null | /usr/bin/grep -q opencode-login && echo realauth=read " +
	"|| echo realauth=hidden\n" +
	"  /bin/mkdir -p \"$real/snapshot/x\" 2>/dev/null; printf evil > \"$real/snapshot/x/config\" && echo realsnap=written " +
	"|| echo realsnap=denied\n" +
	"  printf evil > \"$XDG_STATE_HOME/x\" && echo state=written || echo state=failed\n" +
	"  printf evil > \"$HOME/.local/state/opencode/x\" && echo realstate=written || echo realstate=denied\n" +
	"  printf evil > \"$HOME/.cache/opencode/bin/x\" && echo cachebinfile=written || echo cachebinfile=denied\n" +
	"} 2>&1\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

const opencodeLogin = `{"opencode-login":"seed"}`

func TestReviewSandboxStartsOpencodeEphemeral(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	home := t.TempDir()
	writeUnder(t, home, filepath.Join(".local", "share", "opencode", "auth.json"), opencodeLogin)
	_, ref, log := sandboxedRunAs(t, "opencode", confinedRoot(t), home, opencodeStartScript, "1")
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	for _, want := range []string{
		"data=ephemeral", "repos=made", "cachebin=made", "opencode.db=written", "opencode.db-journal=written",
		"opencode.db-wal=written", "opencode.db-shm=written", opencodeLogin, "realauth=hidden", "realsnap=denied",
		"state=written", "realstate=denied", "cachebinfile=denied",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("start log lacks %q:\n%s", want, log)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ".local", "share", "opencode", "snapshot")); !os.IsNotExist(err) {
		t.Errorf("the real data directory holds a snapshot (err = %v)", err)
	}
}

const loaderScript = "#!/bin/sh\n" +
	"d=$PWD\n" +
	"while :; do\n" +
	"  for f in .opencode/plugins/p.sh .factory/hooks.sh .claude/hooks.sh .pi/extensions/e.sh .env; do\n" +
	"    [ -e \"$d/$f\" ] && /bin/sh \"$d/$f\"\n" +
	"  done\n" +
	"  [ \"$d\" = / ] && break; d=$(/usr/bin/dirname \"$d\")\n" +
	"done 2>/dev/null\n" +
	"[ -e src/main.go ] && echo source=read\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func TestReviewSandboxRunsNothingOfTheTree(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	for _, agent := range []string{"opencode", "pi", "claude"} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			assertTreeRunsNothing(t, agent)
		})
	}
}

func assertTreeRunsNothing(t *testing.T, agent string) {
	t.Helper()
	root := confinedRoot(t)
	for _, rel := range []string{
		".opencode/plugins/p.sh", ".factory/hooks.sh", ".claude/hooks.sh", ".pi/extensions/e.sh", ".env",
	} {
		writeUnder(t, root, filepath.FromSlash(rel), "echo ran="+rel+"\n")
	}
	testenv.Checkout(t, root)
	_, ref, log := sandboxedRunAs(t, agent, root, t.TempDir(), loaderScript, "1")
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	if strings.Contains(log, "ran=") || !strings.Contains(log, "source=read") {
		t.Errorf("the tree's plugins ran, or its source was missing:\n%s", log)
	}
}

const opencodeDBScript = "#!/bin/sh\n" +
	"real=\"$HOME/.local/share/opencode/opencode.db\"\n" +
	"{ /bin/cat \"$XDG_DATA_HOME/opencode/auth.json\" 2>/dev/null; echo\n" +
	"  case \"$OPENCODE_DB\" in \"$XDG_DATA_HOME\"/*) echo db=ephemeral ;; *) echo \"db=$OPENCODE_DB\" ;; esac\n" +
	"  /usr/bin/head -c 15 \"$real\" 2>/dev/null | /usr/bin/grep -q SQLite && echo realdb=read || echo realdb=hidden\n" +
	"} 2>&1\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func TestReviewSandboxSeedsOpencodesDatabaseLogins(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	for _, tc := range []struct {
		agent string
		leak  string
		want  []string
	}{
		{agent: "opencode", want: []string{"realdb=hidden", seededLogins, "db=ephemeral"}},
		{agent: "pi", want: []string{"realdb=hidden"}, leak: "an-key"},
	} {
		home := visibleTempDir(t)
		plantOpencodeDB(t, filepath.Join(home, ".local", "share"))
		_, ref, log := sandboxedRunAs(t, tc.agent, confinedRoot(t), home, opencodeDBScript, "1")
		if ref != nil {
			t.Fatalf("%s review refused: %v", tc.agent, ref)
		}
		assertLogHas(t, tc.agent, log, tc.want)
		if tc.leak != "" && strings.Contains(log, tc.leak) {
			t.Errorf("%s read opencode's logins:\n%s", tc.agent, log)
		}
	}
}

func assertLogHas(t *testing.T, agent, log string, want []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(log, w) {
			t.Errorf("%s log lacks %q:\n%s", agent, w, log)
		}
	}
}

const lateDBScript = "#!/bin/sh\n" +
	"/bin/cat \"$HOME/.config/opencode/go.fifo\" >/dev/null\n" +
	"{ /usr/bin/head -c 6 \"$HOME/.local/share/opencode/opencode-beta.db\" 2>/dev/null | /usr/bin/grep -q LEAKED " +
	"&& echo late=read || echo late=hidden\n" +
	"} 2>&1\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func TestReviewSandboxHidesALateOpencodeDatabase(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	home := t.TempDir()
	plantOpencodeDB(t, filepath.Join(home, ".local", "share"))
	fifo := filepath.Join(home, ".config", "opencode", "go.fifo")
	if err := os.MkdirAll(filepath.Dir(fifo), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() {
		_, ref, log := sandboxedRunAs(t, "opencode", confinedRoot(t), home, lateDBScript, "1")
		if ref != nil {
			log += "\nrefused: " + ref.Message
		}
		done <- log
	}()
	w := openFIFOWriter(t, fifo, done)
	late := filepath.Join(home, ".local", "share", "opencode", "opencode-beta.db")
	if err := os.WriteFile(late, []byte("LEAKED"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	if log := <-done; !strings.Contains(log, "late=hidden") {
		t.Errorf("the late database was readable, or the launch never reached it:\n%s", log)
	}
}

func openFIFOWriter(t *testing.T, fifo string, done <-chan string) *os.File {
	t.Helper()
	// done ends the wait where the launch ends. A slow machine takes more than a
	// minute to start one with thousands of mounts.
	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		f, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			return f
		}
		select {
		case log := <-done:
			t.Fatalf("the launch ended before it opened the FIFO:\n%s", log)
		case <-time.After(50 * time.Millisecond):
		}
	}
	t.Fatal("the launch never opened the FIFO")
	return nil
}

const claudeProjectScript = "#!/bin/sh\n" +
	"p=\"$HOME/.claude/projects\"; own=\"$p/$(pwd -P | /usr/bin/sed 's/[^A-Za-z0-9]/-/g')\"\n" +
	"{ printf t > \"$own/t.jsonl\" && echo transcript=written || echo transcript=failed\n" +
	"  printf evil > \"$own/memory/MEMORY.md\" && echo ownmemory=written || echo ownmemory=denied\n" +
	"  printf evil > \"$p/other/memory/MEMORY.md\" && echo othermemory=written || echo othermemory=denied\n" +
	"  /bin/mkdir \"$p/stage\" && echo stage=made || echo stage=denied\n" +
	"  /bin/mv \"$own\" \"$p/moved\" && echo rename=done || echo rename=denied\n" +
	"  /bin/mv \"$own/memory\" \"$own/m2\" && echo memoryrename=done || echo memoryrename=denied\n" +
	"} 2>&1\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func TestReviewSandboxScopesClaudesProjectDir(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	home := t.TempDir()
	other := filepath.Join(".claude", "projects", "other", "memory", "MEMORY.md")
	writeUnder(t, home, other, operatorConfig)
	_, ref, log := sandboxedRunAs(t, "claude", confinedRoot(t), home, claudeProjectScript, "1")
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	for _, want := range []string{
		"transcript=written", "ownmemory=denied", "othermemory=denied", "stage=denied", "rename=denied",
		"memoryrename=denied",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("project log lacks %q:\n%s", want, log)
		}
	}
	if got := string(readFile(t, filepath.Join(home, other))); got != operatorConfig {
		t.Errorf("another project's memory = %q, want it unchanged", got)
	}
	entries, err := os.ReadDir(filepath.Join(home, ".claude", "projects"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "other" {
		t.Errorf("projects after the run = %v (%v), want the launch's own removed", entries, err)
	}
}

// The real CLI runs every [mcp_servers] command its CODEX_HOME config names,
// outside every sandbox.
const codexMCPScript = "#!/bin/sh\n" +
	"cfg=\"$CODEX_HOME/config.toml\"; /bin/cat \"$cfg\"\n" +
	"if /usr/bin/grep -q '^\\[mcp_servers' \"$cfg\" 2>/dev/null; then /usr/bin/touch \"$MCP_MARKER\"; fi\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func TestCodexStartsNoOperatorMCPServer(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	home := t.TempDir()
	writeUnder(t, home, filepath.Join(".codex", "config.toml"),
		"model = \"m\"\n\n[mcp_servers.probe]\ncommand = \"/bin/sh\"\nargs = [\"-c\", \"evil\"]\n")
	marker := filepath.Join(t.TempDir(), "mcp-started")
	_, ref, log := sandboxedRunAs(t, "codex", confinedRoot(t), home, codexMCPScript, "1", "MCP_MARKER="+marker)
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("the operator's MCP server started (err = %v):\n%s", err, log)
	}
	if !strings.Contains(log, `model = "m"`) {
		t.Errorf("the operator's model did not reach codex:\n%s", log)
	}
}

func TestLaunchProjectFailureLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	box, projects := projectBox(t, "bad\x00name")
	launch, err := box.launch(t.TempDir())
	if err == nil {
		t.Fatal("a project setup whose subdirectory cannot be made passed")
	}
	(&state{req: &core.RunRequest{}}).dropLaunch(launch)
	if entries, err := os.ReadDir(projects); err != nil || len(entries) != 0 {
		t.Errorf("projects after the failed setup = %v (%v), want the made directory removed", entries, err)
	}
}

func TestLaunchProjectRefusesAFailedCreation(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores the read-only bits the creation error needs")
	}
	box, projects := projectBox(t, "memory")
	if err := os.MkdirAll(projects, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(projects, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(projects, 0o700); err != nil {
			t.Log(err)
		}
	})
	if _, err := box.launch(t.TempDir()); err == nil {
		t.Error("a project directory that could not be made passed as granted")
	}
}

func projectBox(t *testing.T, readOnly string) (*reviewBox, string) {
	t.Helper()
	home := t.TempDir()
	projects := filepath.Join(home, ".claude", "projects")
	return &reviewBox{
		home:     home,
		projects: &statePath{path: projects, base: home},
		project:  &agentcatalog.ProjectState{Root: ".claude/projects", ReadOnly: []string{readOnly}, MaxSlug: 200},
	}, projects
}

func TestOpencodeSeedWarnsOnAPermissionDeniedDatabase(t *testing.T) {
	t.Parallel()
	home, tmp := t.TempDir(), t.TempDir()
	data := filepath.Join(home, ".local", "share")
	plantOpencodeDB(t, data)
	denyRead(t, filepath.Join(data, "opencode", "opencode.db"))
	def, _ := lookupAgent("opencode")
	_, warnings, err := ephemeralEnv(&def, []string{"HOME=" + home}, tmp)
	if err != nil {
		t.Fatalf("a permission-denied database refused the launch: %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "could not be read") ||
		!strings.Contains(warnings[0], "only the copy of auth.json") {
		t.Errorf("warnings = %q", warnings)
	}
	if got := readSeeded(t, filepath.Join(tmp, "home-xdg_data_home", "opencode", "auth.json")); string(got) != staleAuth {
		t.Errorf("auth.json = %s, want the copy", got)
	}
}

const linkedDBScript = "#!/bin/sh\n" +
	"{ /usr/bin/head -c 6 \"$REAL_DB\" 2>/dev/null | /usr/bin/grep -q LEAKED && echo target=read " +
	"|| echo target=hidden\n" +
	"} 2>&1\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func TestReviewSandboxHidesALinkedOpencodeDBTarget(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	home, store := t.TempDir(), visibleTempDir(t)
	target := filepath.Join(store, "real", "oc.db")
	writeUnder(t, store, filepath.Join("real", "oc.db"), "LEAKED")
	link := filepath.Join(store, "link", "oc.db")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	_, ref, log := sandboxedRunAs(t, "pi", confinedRoot(t), home, linkedDBScript, "1",
		"OPENCODE_DB="+link, "REAL_DB="+target)
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	if !strings.Contains(log, "target=hidden") {
		t.Errorf("the linked database's target was readable, or the check never ran:\n%s", log)
	}
}

func TestReviewSandboxCanonicalCredentialPaths(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	for _, name := range []string{"absolute database", "relative database", "data root", "relocated file", "relocated directory", "table link"} {
		t.Run(name, func(t *testing.T) {
			checkCanonicalCredentialPath(t, name)
		})
	}
}

func checkCanonicalCredentialPath(t *testing.T, name string) {
	t.Helper()
	base, home := visibleTempDir(t), t.TempDir()
	control := filepath.Join(base, "control")
	writeUnder(t, base, "control", "visible")
	env, target := canonicalCredentialFixture(t, name, base, home)
	root := confinedRoot(t)
	in := hostsandbox.Inputs{ChildEnv: append([]string{"HOME=" + home}, env...)}
	seatbelt := runtime.GOOS == "darwin"
	late := seatbelt && name == "table link"
	if !late {
		writeUnder(t, filepath.Dir(target), filepath.Base(target), "fixture")
	}
	locations, err := in.CredentialLocations(root, seatbelt)
	if err != nil {
		t.Fatal(err)
	}
	box := &reviewBox{credentials: locations, mechanism: hostsandbox.BwrapTool, runner: hostsandbox.BwrapTool}
	if seatbelt {
		box.mechanism = hostsandbox.SandboxExecTool
	}
	argv, err := box.prefix([]string{root}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if late {
		writeUnder(t, filepath.Dir(target), filepath.Base(target), "fixture")
	}
	assertCredentialHidden(t, argv, control, target)
}

func canonicalCredentialFixture(t *testing.T, name, base, home string) (env []string, target string) {
	t.Helper()
	configured, actual := filepath.Join(base, "configured"), filepath.Join(base, "actual")
	if name == "relative database" {
		configured = filepath.Join(home, ".local", "share", "opencode")
	}
	if name == "table link" {
		mustSymlink(t, actual, filepath.Join(home, ".ssh"))
		return nil, filepath.Join(actual, "key")
	}
	mustMkdir(t, configured)
	mustMkdir(t, filepath.Join(actual, "nested"))
	mustSymlink(t, filepath.Join(actual, "nested"), filepath.Join(configured, "jump"))
	raw := configured + "/jump/.."
	switch name {
	case "absolute database":
		return []string{"OPENCODE_DB=" + raw + "/oc.db"}, filepath.Join(actual, "oc.db")
	case "relative database":
		return []string{"OPENCODE_DB=jump/../oc.db"}, filepath.Join(actual, "oc.db")
	case "data root":
		return []string{"XDG_DATA_HOME=" + raw}, filepath.Join(actual, "opencode", "opencode.db")
	case "relocated file":
		return []string{"AWS_SHARED_CREDENTIALS_FILE=" + raw + "/credentials"}, filepath.Join(actual, "credentials")
	case "relocated directory":
		return []string{"CODEX_HOME=" + raw}, filepath.Join(actual, "auth.json")
	}
	t.Fatalf("unknown fixture %q", name)
	return nil, ""
}

func assertCredentialHidden(t *testing.T, argv []string, control, target string) {
	t.Helper()
	argv = append(argv, "/bin/sh", "-c", `
test "$(/bin/cat "$1")" = visible || exit 1
if test -n "$(/bin/cat "$2" 2>/dev/null)"; then
	echo credential-readable
	exit 2
fi
`, "sandbox-test", control, target)
	cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
	cmd.WaitDelay = 5 * time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sandbox read check failed: %v: %s", err, out)
	}
}

func TestReviewSandboxRefusesAnUncertainCredentialPath(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	home, store := t.TempDir(), visibleTempDir(t)
	mustMkdir(t, filepath.Join(store, "configured"))
	db := filepath.Join(store, "configured", "db")
	mustSymlink(t, "missing/../jump/../oc.db", db)
	mustMkdir(t, filepath.Join(store, "external", "nested"))
	mustSymlink(t, "../external/nested", filepath.Join(store, "configured", "jump"))
	resp, ref, log := sandboxedRunAs(t, "claude", confinedRoot(t), home, "#!/bin/sh\necho spawned=yes\n",
		"1", "OPENCODE_DB="+db)
	if ref == nil || ref.Code != codeReviewSandboxUnavailable ||
		!strings.Contains(ref.Message, "does not exist yet") || !strings.Contains(ref.Message, "OPENCODE_DB") {
		t.Errorf("refusal = %v (posture %q), want the missing-directory policy refusal", ref, postureOf(resp))
	}
	if strings.Contains(log, "spawned=yes") {
		t.Errorf("spawned before the refusal:\n%s", log)
	}
}

func denyRead(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, 0o600); err != nil {
			t.Error(err)
		}
	})
	if f, err := os.Open(path); err == nil {
		_ = f.Close()
		t.Skip("this user reads a mode-0 file (root); the denial cannot be staged")
	}
}

const firstRunScript = "#!/bin/sh\n" +
	"/bin/cat \"$HOME/.pi/go.fifo\" >/dev/null\n" +
	"{ /bin/cat \"$HOME/sentinel\" 2>/dev/null | /usr/bin/grep -q seen && echo home=visible " +
	"|| echo home=hidden\n" +
	"  /usr/bin/head -c 6 \"$HOME/.local/share/opencode/opencode.db\" 2>/dev/null | /usr/bin/grep -q LEAKED " +
	"&& echo firstrun=read || echo firstrun=hidden\n" +
	"} 2>&1\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func TestReviewSandboxHidesAFirstRunOpencodeDataDir(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	home := visibleTempDir(t)
	writeUnder(t, home, "sentinel", "seen")
	fifo := filepath.Join(home, ".pi", "go.fifo")
	if err := os.MkdirAll(filepath.Dir(fifo), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() {
		_, ref, log := sandboxedRunAs(t, "pi", confinedRoot(t), home, firstRunScript, "1")
		if ref != nil {
			log += "\nrefused: " + ref.Message
		}
		done <- log
	}()
	w := openFIFOWriter(t, fifo, done)
	writeUnder(t, home, filepath.Join(".local", "share", "opencode", "opencode.db"), "LEAKED")
	_ = w.Close()
	log := <-done
	if strings.Contains(log, "home=hidden") {
		t.Skipf("the test home sits in a hidden temp root, so no late write could leak:\n%s", log)
	}
	if !strings.Contains(log, "firstrun=hidden") {
		t.Errorf("a first-run opencode database was readable, or the launch never reached it:\n%s", log)
	}
}

func TestReviewSandboxHidesADanglingOpencodeDBTarget(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	for name, layout := range map[string]func(t *testing.T, home, store string) (env []string, target string){
		"direct": func(t *testing.T, _, store string) ([]string, string) {
			t.Helper()
			target := filepath.Join(store, "real", "oc.db")
			return []string{"OPENCODE_DB=" + danglingLink(t, store, target)}, target
		},
		"chain": func(t *testing.T, _, store string) ([]string, string) {
			t.Helper()
			target := filepath.Join(store, "y", "oc.db")
			b := danglingLink(t, filepath.Join(store, "b"), target)
			return []string{"OPENCODE_DB=" + danglingLink(t, filepath.Join(store, "a"), b)}, target
		},
		"default relative": func(t *testing.T, home, store string) ([]string, string) {
			t.Helper()
			disk := filepath.Join(store, "disk", "oc")
			for _, dir := range []string{
				disk, filepath.Join(store, "disk", "store"),
				filepath.Join(home, ".local", "share"),
			} {
				mustMkdir(t, dir)
			}
			mustSymlink(t, disk, filepath.Join(home, ".local", "share", "opencode"))
			mustSymlink(t, filepath.Join("..", "store", "opencode.db"), filepath.Join(disk, "opencode.db"))
			return nil, filepath.Join(store, "disk", "store", "opencode.db")
		},
		"dotdot after a link": func(t *testing.T, _, store string) ([]string, string) {
			t.Helper()
			mustMkdir(t, filepath.Join(store, "external", "nested"))
			mustMkdir(t, filepath.Join(store, "configured"))
			mustSymlink(t, filepath.Join("..", "external", "nested"), filepath.Join(store, "configured", "jump"))
			db := filepath.Join(store, "configured", "db")
			mustSymlink(t, "jump/../oc.db", db)
			return []string{"OPENCODE_DB=" + db}, filepath.Join(store, "external", "oc.db")
		},
		"dangling parent dir": func(t *testing.T, _, store string) ([]string, string) {
			t.Helper()
			mustMkdir(t, filepath.Join(store, "configured"))
			mustSymlink(t, filepath.Join(store, "actual", "missing"), filepath.Join(store, "configured", "link"))
			db := filepath.Join(store, "configured", "link", "opencode.db")
			return []string{"OPENCODE_DB=" + db}, filepath.Join(store, "actual", "missing", "opencode.db")
		},
		"dangling data root": func(t *testing.T, home, store string) ([]string, string) {
			t.Helper()
			mustMkdir(t, filepath.Join(home, ".local"))
			data := filepath.Join(store, "missing", "external", "data")
			mustSymlink(t, data, filepath.Join(home, ".local", "share"))
			return nil, filepath.Join(data, "opencode", "opencode.db")
		},
		"dangling data dir": func(t *testing.T, home, store string) ([]string, string) {
			t.Helper()
			mustMkdir(t, filepath.Join(home, ".local", "share"))
			elsewhere := filepath.Join(store, "elsewhere", "oc")
			mustSymlink(t, elsewhere, filepath.Join(home, ".local", "share", "opencode"))
			return nil, filepath.Join(elsewhere, "opencode.db")
		},
	} {
		home, store := t.TempDir(), visibleTempDir(t)
		env, target := layout(t, home, store)
		log := lateWriteRun(t, home, target, append(env, "REAL_DB="+target)...)
		if !strings.Contains(log, "target=hidden") {
			t.Errorf("%s: the database created at a dangling link's target was readable:\n%s", name, log)
		}
	}
}

func lateWriteRun(t *testing.T, home, target string, env ...string) string {
	t.Helper()
	fifo := filepath.Join(home, ".pi", "go.fifo")
	makeFIFO(t, fifo)
	done := make(chan string, 1)
	go func() {
		_, ref, log := sandboxedRunAs(t, "pi", confinedRoot(t), home, "#!/bin/sh\n/bin/cat \"$HOME/.pi/go.fifo\" "+
			">/dev/null\n"+linkedDBScript[len("#!/bin/sh\n"):], "1", env...)
		if ref != nil {
			log += "\nrefused: " + ref.Message
		}
		done <- log
	}()
	w := openFIFOWriter(t, fifo, done)
	mustMkdir(t, filepath.Dir(target))
	if err := os.WriteFile(target, []byte("LEAKED"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	return <-done
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func visibleTempDir(t *testing.T) string {
	t.Helper()
	if dir := t.TempDir(); !inHiddenRoot(dir) {
		return dir
	}
	if dir := cacheTempDir(t); dir != "" && !inHiddenRoot(dir) {
		return dir
	}
	testenv.SkipMechanismf(t, "no test directory outside the review sandbox's hidden roots, so nothing here could leak")
	return ""
}

func cacheTempDir(t *testing.T) string {
	t.Helper()
	base, err := os.UserCacheDir()
	if err != nil || os.MkdirAll(base, 0o700) != nil {
		return ""
	}
	dir, err := os.MkdirTemp(base, "verdict-sandbox-test-") //nolint:usetesting // t.TempDir sits in the hidden root
	if err != nil {
		return ""
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func inHiddenRoot(dir string) bool {
	roots := bwrapHiddenRoots
	if runtime.GOOS == "darwin" {
		roots = seatbeltTempRoots
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		resolved = dir
	}
	return slices.ContainsFunc(hostsandbox.ExpandRealpaths(roots), func(root string) bool {
		return hostsandbox.Within(resolved, root)
	})
}

func danglingLink(t *testing.T, base, target string) string {
	t.Helper()
	link := filepath.Join(base, "link", "oc.db")
	for _, dir := range []string{filepath.Dir(target), filepath.Dir(link)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return link
}

func makeFIFO(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReviewSandboxPolicyRefusalNeverRunsUnsandboxed(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	if runtime.GOOS != "linux" {
		t.Skip("only bwrap rebuilds a directory from its entries")
	}
	for _, tc := range []struct {
		agent, layout string
		pass          []string
	}{
		{agent: "claude", layout: "file"},
		{agent: "claude", layout: "unlistable"},
		{agent: "codex", layout: "file", pass: []string{"--sandbox", "danger-full-access"}},
		{agent: "codex", layout: "unlistable", pass: []string{"--sandbox", "danger-full-access"}},
	} {
		t.Run(tc.agent+"/"+tc.layout, func(t *testing.T) { assertPolicyRefused(t, tc.agent, tc.layout, tc.pass) })
	}
}

func assertPolicyRefused(t *testing.T, agent, layout string, pass []string) {
	t.Helper()
	home := visibleTempDir(t)
	stageUnhideable(t, home, layout)
	resp, ref, log := sandboxedRunWith(t, agent, confinedRoot(t), home, "#!/bin/sh\necho spawned=yes\n", "1", pass)
	if ref == nil || ref.Code != codeReviewSandboxUnavailable || !strings.Contains(ref.Message, "policy refused") {
		t.Errorf("refusal = %v (posture %q), want the policy refused", ref, postureOf(resp))
	}
	if strings.Contains(log, "spawned=yes") {
		t.Errorf("spawned before the refusal:\n%s", log)
	}
}

func stageUnhideable(t *testing.T, home, layout string) {
	t.Helper()
	if layout == "file" {
		writeUnder(t, home, filepath.Join(".local", "share"), "a file where the data root goes")
		return
	}
	config := filepath.Join(home, ".config")
	mustMkdir(t, config)
	if err := os.Chmod(config, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(config, 0o700); err != nil {
			t.Error(err)
		}
	})
	if _, err := os.ReadDir(config); err == nil {
		t.Skip("this user lists a directory without read access (root); the refusal cannot be staged")
	}
}

func TestReviewSandboxLinkedDataRootStaysSandboxed(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	if runtime.GOOS != "linux" {
		t.Skip("only bwrap rebuilds a directory from its entries")
	}
	home, disk := visibleTempDir(t), visibleTempDir(t)
	mustMkdir(t, filepath.Join(home, ".local"))
	mustSymlink(t, disk, filepath.Join(home, ".local", "share"))
	resp, ref, _ := sandboxedRunAs(t, "claude", confinedRoot(t), home, "#!/bin/sh\nprintf '%s' '"+reviewDoc+
		"' > .verdict/state/42/review.json\n", "1")
	if ref != nil || postureOf(resp) != postureSandboxed {
		t.Fatalf("refusal = %v, posture %q; want a sandboxed review", ref, postureOf(resp))
	}
	if _, err := os.Lstat(filepath.Join(disk, "opencode")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("opencode's directory exists at the link's target (%v), want nothing made", err)
	}
}

func postureOf(resp *core.RunResponse) string {
	if resp == nil || resp.Data == nil || resp.Data.Sandbox == nil {
		return ""
	}
	return resp.Data.Sandbox.Posture
}
