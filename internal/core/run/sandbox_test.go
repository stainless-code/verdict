package run

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
)

type hostScripted struct {
	argvs [][]string
	scripted
	probes    int
	probeExit int
}

func (*hostScripted) SimulatesProcesses() bool { return false }

func (h *hostScripted) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if _, _, git := gitcmd.Split(cmd.Argv); !git {
		h.argvs = append(h.argvs, cmd.Argv)
	}
	if isProbe(cmd.Argv) {
		h.probes++
		return core.Result{ExitCode: h.probeExit, Stderr: "bwrap: setting up uid map: Permission denied"}, nil
	}
	return h.scripted.Run(ctx, cmd)
}

func isProbe(argv []string) bool {
	return len(argv) > 1 && (argv[len(argv)-1] == "true" || argv[len(argv)-1] == reviewProbeScript)
}

func lookNoSandbox(name string) (string, error) {
	if name == "bwrap" || name == "/usr/bin/sandbox-exec" {
		return "", exec.ErrNotFound
	}
	return "/opt/agents/" + name, nil
}

func sandboxRequest(t *testing.T, agent string, look func(string) (string, error)) (*core.RunRequest, *hostScripted) {
	t.Helper()
	root := fixtureRoot(t)
	dir := bundleDir(root)
	cmdr := &hostScripted{write: func() { writeReview(t, dir) }}
	req := request(root, cmdr)
	req.Agent = agent
	req.LookPath = look
	req.UnsandboxedOptOut = true
	req.AllowAgentShell = true
	req.Environ = append(req.Environ, "HOME="+t.TempDir())
	return req, cmdr
}

func lookEverything(name string) (string, error) { return "/opt/agents/" + name, nil }

func TestReviewWithoutSandboxRefusesEveryAgent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		agent string
		shell bool
	}{{agent: "pi"}, {agent: "opencode"}, {agent: "claude"}, {agent: "claude", shell: true}} {
		t.Run(fmt.Sprintf("%s shell=%t", tc.agent, tc.shell), func(t *testing.T) {
			t.Parallel()
			req, cmdr := sandboxRequest(t, tc.agent, lookNoSandbox)
			req.AllowShell = tc.shell
			_, ref := Run(t.Context(), req)
			assertUnavailable(t, ref, remedyByGOOS[runtime.GOOS]+", or pass --allow-unsandboxed-review to review "+
				"without the sandbox")
			if cmdr.calls != 0 || cmdr.probes != 0 {
				t.Errorf("agent runs = %d, probes = %d; want nothing started after the refusal", cmdr.calls, cmdr.probes)
			}
		})
	}
}

var remedyByGOOS = map[string]string{
	"linux": "install bubblewrap and let it create user and network namespaces (verdict doctor names the command)",
	"darwin": "fix the Seatbelt failure above: check that /usr/bin/sandbox-exec exists and runs, and that " +
		"verdict is not already inside another sandbox",
	"windows": "no review sandbox exists on windows; review on macOS or Linux",
}

func TestSandboxRemedyNamesWhatFixesTheHost(t *testing.T) {
	t.Parallel()
	for goos, want := range map[string]string{
		"linux": "install bubblewrap and let it create user and network namespaces (verdict doctor names the command)",
		"darwin": "fix the Seatbelt failure above: check that /usr/bin/sandbox-exec exists and runs, and that " +
			"verdict is not already inside another sandbox",
		"windows": "no review sandbox exists on windows; review on macOS or Linux",
		"plan9":   "no review sandbox exists on plan9; review on macOS or Linux",
	} {
		if got := sandboxRemedy(goos); got != want {
			t.Errorf("sandboxRemedy(%q) = %q, want %q", goos, got, want)
		}
	}
	req, _ := sandboxRequest(t, "claude", lookNoSandbox)
	req.UnsandboxedOptOut = false
	_, ref := Run(t.Context(), req)
	assertUnavailable(t, ref, "; "+remedyByGOOS[runtime.GOOS])
	if strings.Contains(ref.Message, flagAllowUnsandboxed) {
		t.Errorf("message = %q, want no opt-out on a verb without it", ref.Message)
	}
}

func TestReviewWithoutSandboxClaudeOptOutRunsBare(t *testing.T) {
	t.Parallel()
	req, cmdr := sandboxRequest(t, "claude", lookNoSandbox)
	req.AllowUnsandboxedReview = true
	resp := runBoxed(t, req)
	assertWarning(t, resp.Warnings, "--allow-unsandboxed-review: claude reviews without verdict's OS sandbox — "+
		"a prompt-injected diff can make it write anywhere you can, so also run commands, and read your credentials")
	assertUnwrapped(t, cmdr, "claude")
	assertPosture(t, resp, "none", "unsandboxed")
	if cmdr.calls != 1 {
		t.Errorf("agent runs = %d, want 1", cmdr.calls)
	}
}

func TestReviewWithoutSandboxPrintReportsUnavailable(t *testing.T) {
	t.Parallel()
	req, cmdr := sandboxRequest(t, "claude", lookNoSandbox)
	req.Print = true
	resp := runBoxed(t, req)
	assertPosture(t, resp, "none", "unavailable")
	if len(cmdr.argvs) != 0 {
		t.Errorf("a render ran %v", cmdr.argvs)
	}
}

func assertUnavailable(t *testing.T, ref *core.RefusalError, want string) {
	t.Helper()
	if ref == nil || ref.Code != "review-sandbox-unavailable" || !strings.Contains(ref.Message, want) {
		t.Fatalf("refusal = %v, want review-sandbox-unavailable carrying %q", ref, want)
	}
}

func TestReviewOptOutRunsUnwrappedAndWarns(t *testing.T) {
	t.Parallel()
	req, cmdr := sandboxRequest(t, "pi", lookNoSandbox)
	req.AllowUnsandboxedReview = true
	resp := runBoxed(t, req)
	assertWarning(t, resp.Warnings, "--allow-unsandboxed-review: pi reviews without verdict's OS sandbox — "+
		"a prompt-injected diff can make it write anywhere you can, so also run commands, and read your credentials")
	assertUnwrapped(t, cmdr, "pi")
	assertPosture(t, resp, "none", "unsandboxed")
}

func runBoxed(t *testing.T, req *core.RunRequest) *core.RunResponse {
	t.Helper()
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("Run refused: %v", ref)
	}
	return resp
}

func keepOwnSandbox(req *core.RunRequest) {
	req.AllowUnsandboxedReview = runtime.GOOS == "linux"
}

func assertUnwrapped(t *testing.T, cmdr *hostScripted, agent string) {
	t.Helper()
	if cmdr.cmd == nil || cmdr.cmd.Argv[0] != agent {
		t.Errorf("launch = %+v, want %s unwrapped", cmdr.cmd, agent)
	}
}

func TestReviewWithoutSandboxCodexRunsInItsOwnSandboxAndWarns(t *testing.T) {
	t.Parallel()
	req, cmdr := sandboxRequest(t, "codex", lookNoSandbox)
	keepOwnSandbox(req)
	resp := runBoxed(t, req)
	assertWarning(t, resp.Warnings, "codex runs in its own sandbox (--sandbox workspace-write -c "+
		"sandbox_workspace_write.exclude_slash_tmp=true -c sandbox_workspace_write.writable_roots=[]), "+
		"not verdict's review sandbox")
	assertUnwrapped(t, cmdr, "codex")
	assertPosture(t, resp, "none", "self-sandboxed")
}

func TestCodexSkipsTheReviewSandboxForItsOwn(t *testing.T) {
	t.Parallel()
	req, cmdr := sandboxRequest(t, "codex", lookEverything)
	keepOwnSandbox(req)
	resp := runBoxed(t, req)
	if cmdr.probes != 0 || !slices.Contains(cmdr.cmd.Argv, "workspace-write") {
		t.Errorf("probes = %d, launch argv = %v; want codex under its own sandbox, nothing probed",
			cmdr.probes, cmdr.cmd.Argv)
	}
	assertUnwrapped(t, cmdr, "codex")
	assertPosture(t, resp, "none", "self-sandboxed")
}

func TestReviewSandboxProbeFailureRefuses(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skipf("%s has no review sandbox to probe", runtime.GOOS)
	}
	req, cmdr := sandboxRequest(t, "pi", lookEverything)
	cmdr.probeExit = 1
	_, ref := Run(t.Context(), req)
	assertUnavailable(t, ref, "could not create the sandbox (exit 1: bwrap: setting up uid map")
	probes := 1
	if runtime.GOOS == "linux" {
		probes = 2
	}
	if cmdr.probes != probes || cmdr.calls != 0 {
		t.Errorf("probes = %d, agent runs = %d; want %d and no agent", cmdr.probes, cmdr.calls, probes)
	}
}

func TestReviewSandboxPrintShowsTheWrapper(t *testing.T) {
	t.Parallel()
	req, cmdr := sandboxRequest(t, "pi", lookEverything)
	req.Print = true
	resp := runBoxed(t, req)
	if len(cmdr.argvs) != 0 {
		t.Errorf("a render ran %v", cmdr.argvs)
	}
	want, ok := printedWrapper[runtime.GOOS]
	if !ok {
		assertPosture(t, resp, "none", "unavailable")
		return
	}
	assertPosture(t, resp, want.mechanism, "sandboxed")
	joined := strings.Join(resp.Data.Sandbox.Wrapper, " ")
	for _, part := range want.parts {
		if !strings.Contains(joined, part) {
			t.Errorf("wrapper = %q, want it to carry %q", joined, part)
		}
	}
}

var printedWrapper = map[string]struct {
	mechanism string
	parts     []string
}{
	"darwin": {mechanism: "sandbox-exec", parts: []string{
		"/usr/bin/sandbox-exec -p (version 1)(allow default)",
		`(deny network-outbound (remote ip "localhost:*"))`,
		`(allow file-read* (subpath "{snapshot}"))(allow file-read* file-write* (subpath "{snapshot}/{answer}"))`,
		`/\\.ssh[^/]*(/|$)"))`,
	}},
	"linux": {mechanism: "bwrap", parts: []string{
		"bwrap --ro-bind / / ",
		" --dev /dev --proc /proc --unshare-pid --cap-drop ALL --unshare-net ",
		"--ro-bind {snapshot} {snapshot} --bind {snapshot}/{answer} {snapshot}/{answer} --bind {snapshot}/tmp {snapshot}/tmp ",
		" /run/verdict-egress/verdict ",
		"--new-session --die-with-parent -- /run/verdict-egress/verdict --verdict-egress-relay 3 18080 - --",
	}},
}

func assertPosture(t *testing.T, resp *core.RunResponse, mechanism, posture string) {
	t.Helper()
	box := resp.Data.Sandbox
	if box == nil || box.Mechanism != mechanism || box.Posture != posture {
		t.Errorf("sandbox = %+v, want %s/%s", box, mechanism, posture)
	}
}

func assertWarning(t *testing.T, warnings []string, want string) {
	t.Helper()
	if !slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, want) }) {
		t.Errorf("warnings = %q, want one carrying %q", warnings, want)
	}
}

func TestReviewSandboxPolicyErrorRefusesOutright(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skipf("%s has no review sandbox policy to build", runtime.GOOS)
	}
	req, cmdr := sandboxRequest(t, "claude", lookEverything)
	req.Environ = append(req.Environ, "CLAUDE_CONFIG_DIR=/")
	_, ref := Run(t.Context(), req)
	assertUnavailable(t, ref, "review sandbox policy refused")
	if cmdr.calls != 0 || cmdr.probes != 0 {
		t.Errorf("agent runs = %d, probes = %d; want nothing started", cmdr.calls, cmdr.probes)
	}
}

func TestClaudeRefusesWithoutSandboxWhateverItsSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, settings string }{
		{name: "reads only", settings: `{"permissions":{"allow":["Read","Bash(git status)"]}}`},
		{name: "bare Write", settings: `{"permissions":{"allow":["Write"]}}`},
		{name: "one home file", settings: `{"permissions":{"allow":["Edit(~/.zshrc)"]}}`},
		{name: "unparseable", settings: `{"permissions":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req, cmdr := sandboxRequest(t, "claude", lookNoSandbox)
			home := t.TempDir()
			writeUnder(t, home, filepath.Join(".claude", "settings.json"), tc.settings)
			req.Environ = append(req.Environ, "HOME="+home)
			_, ref := Run(t.Context(), req)
			assertUnavailable(t, ref, "--allow-unsandboxed-review")
			if cmdr.calls != 0 {
				t.Errorf("the agent ran %d time(s) after the refusal", cmdr.calls)
			}
		})
	}
}

func TestCodexOperatorSandboxSpellingsVoidItsOwn(t *testing.T) {
	t.Parallel()
	for _, pass := range [][]string{
		{"-sdanger-full-access"},
		{"-c", "sandbox_mode=danger-full-access"},
		{"--config=sandbox_mode=x"},
		{"-p", "wide"},
		{"--profile", "wide"},
		{"--remote", "ws://127.0.0.1:1"},
		{"--trust"},
		{"-o", "/tmp/last"},
		{"--output-last-message=/tmp/last"},
		{"--enable", "x"},
		{"--disable=x"},
	} {
		t.Run(strings.Join(pass, " "), func(t *testing.T) {
			t.Parallel()
			req, cmdr := sandboxRequest(t, "codex", lookNoSandbox)
			req.PassThrough = pass
			_, ref := Run(t.Context(), req)
			assertUnavailable(t, ref, "your `--` arguments decide its permissions")
			if cmdr.calls != 0 {
				t.Errorf("the agent ran %d time(s) after the refusal", cmdr.calls)
			}
		})
	}
}

func TestReviewSandboxRefusalNamesTheOptOutOnlyWhereItExists(t *testing.T) {
	t.Parallel()
	req, _ := sandboxRequest(t, "pi", lookNoSandbox)
	req.UnsandboxedOptOut = false
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != codeReviewSandboxUnavailable || strings.Contains(ref.Message, flagAllowUnsandboxed) {
		t.Fatalf("refusal = %v, want review-sandbox-unavailable naming no opt-out", ref)
	}
}

func TestStateEntriesResolveRelativeRelocations(t *testing.T) {
	t.Parallel()
	def, _ := lookupAgent("claude")
	home := t.TempDir()
	env, err := absConfigHomes([]string{"HOME=" + home, "CLAUDE_CONFIG_DIR=rel/claude"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := stateEntries(&def, home, env, def.StateWritable)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(resolvedTestCwd(t), "rel", "claude", "debug"); got[0].path != want || !got[0].relocated {
		t.Errorf("claude's debug = %s (relocated %v), want %s", got[0].path, got[0].relocated, want)
	}
}

func resolvedTestCwd(t *testing.T) string {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func TestSeatbeltReviewProfileShape(t *testing.T) {
	t.Parallel()
	posixOnly(t)
	home := t.TempDir()
	box := &reviewBox{
		home:        home,
		credentials: []string{filepath.Join(home, ".ssh")},
		state: []statePath{
			{path: filepath.Join(home, ".pi", "agent", "sessions"), base: home},
			{path: filepath.Join(home, ".pi", "agent", "auth.json"), base: home, prefix: true},
		},
		readOnly: []statePath{{path: filepath.Join(home, ".pi", "agent", "extensions"), base: home}},
	}
	profile, err := seatbeltReviewProfile([]string{"/w/verdict-snapshot-1-2"}, "", box)
	if err != nil {
		t.Fatal(err)
	}
	sessions := filepath.Join(home, ".pi", "agent", "sessions")
	ordered := []string{
		`(deny user-preference-write)`,
		`(deny mach-lookup)`,
		`(allow mach-lookup (global-name "com.apple.system.opendirectoryd.libinfo")`,
		`(deny network-outbound (remote unix-socket))`,
		`(deny file-read* (subpath "/private/tmp"))`,
		`(deny file-read* (regex "^/w/verdict-snapshot-"))`,
		`(allow file-read* file-write* (subpath "/w/verdict-snapshot-1-2"))`,
		`/\\.ssh[^/]*(/|$)"))`,
		`(allow file-read* file-write* (subpath "` + sessions + `"))`,
		`auth\\.json[^/]*$"))`,
		`(deny file-write* (literal "` + sessions + `"))`,
		`(deny file-write* (subpath "` + filepath.Join(home, ".pi", "agent", "extensions") + `"))`,
	}
	assertInOrder(t, profile, ordered)
	if strings.Count(profile, "(allow mach-lookup") != 1 || strings.Contains(profile, `"com.apple.SecurityServer"`) {
		t.Errorf("a launch that does not own the keychain reaches more than the Mach allowlist:\n%s", profile)
	}
}

// Seatbelt applies the last matching rule.
func TestSeatbeltReviewProfileDeniesLoopback(t *testing.T) {
	t.Parallel()
	posixOnly(t)
	box := &reviewBox{home: t.TempDir()}
	profile, err := seatbeltReviewProfile([]string{"/w/verdict-snapshot-1-2"}, "", box)
	if err != nil {
		t.Fatal(err)
	}
	const deny = `(deny network-outbound (remote ip "localhost:*"))`
	if got := strings.Count(profile, deny); got != 1 {
		t.Fatalf("the profile carries the loopback denial %d times, want once:\n%s", got, profile)
	}
	for _, allow := range []string{
		`(allow default)`,
		`(allow network-outbound (remote unix-socket (path-literal "/private/var/run/mDNSResponder")))`,
		`(allow network-outbound (remote unix-socket (path-literal "/private/var/run/syslog")))`,
	} {
		assertInOrder(t, profile, []string{allow, deny})
	}
	if _, tail, _ := strings.Cut(profile, deny); strings.Contains(tail, "network") {
		t.Errorf("a network rule follows the loopback denial, and the last matching rule wins:\n%s", profile)
	}
}

func TestSeatbeltReviewProfileAllowsListedLoopbackPorts(t *testing.T) {
	t.Parallel()
	posixOnly(t)
	box := &reviewBox{home: t.TempDir(), loopbackPorts: []int{11434, 1234}}
	profile, err := seatbeltReviewProfile([]string{"/w/verdict-snapshot-1-2"}, "", box)
	if err != nil {
		t.Fatal(err)
	}
	const deny = `(deny network-outbound (remote ip "localhost:*"))`
	_, tail, _ := strings.Cut(profile, deny)
	want := `(allow network-outbound (remote ip "localhost:11434"))` +
		`(allow network-outbound (remote ip "localhost:1234"))`
	if !strings.HasPrefix(tail, want) {
		t.Errorf("the rules after the loopback denial are %q, want %q first:\n%s", tail, want, profile)
	}
	if rest := strings.TrimPrefix(tail, want); strings.Contains(rest, "network") {
		t.Errorf("a network rule follows the listed ports, and the last matching rule wins:\n%s", profile)
	}
	for _, unlisted := range []string{"127.0.0.1", "::1", "localhost:80", "localhost:8080"} {
		if strings.Contains(profile, unlisted+`"`) {
			t.Errorf("the profile names %s, which settings did not list:\n%s", unlisted, profile)
		}
	}
}

func TestSeatbeltProfileDeniesLoopbackForEveryRow(t *testing.T) {
	t.Parallel()
	posixOnly(t)
	seen := 0
	for _, row := range agentcatalog.All() {
		if row.Launch != nil {
			seen++
			assertRowDeniesLoopback(t, row.Name, shippedRowProfile(t, row.Launch))
		}
	}
	if seen == 0 {
		t.Fatal("the catalog has no launch row to check")
	}
}

func assertRowDeniesLoopback(t *testing.T, name, profile string) {
	t.Helper()
	if got := strings.Count(profile, seatbeltLoopbackDenial); got != 1 {
		t.Errorf("%s: the profile carries the loopback denial %d times, want once:\n%s", name, got, profile)
	}
	if _, tail, _ := strings.Cut(profile, seatbeltLoopbackDenial); strings.Contains(tail, "(remote ip") {
		t.Errorf("%s: an address rule follows the loopback denial before any launch chose a port:\n%s", name, profile)
	}
}

func TestSeatbeltProfileAllowsOnlyTheLaunchsServerPort(t *testing.T) {
	t.Parallel()
	posixOnly(t)
	box := &reviewBox{home: t.TempDir(), loopbackPorts: []int{11434}, serverPort: 50123}
	profile, err := seatbeltReviewProfile([]string{"/w/verdict-snapshot-1-2"}, "", box)
	if err != nil {
		t.Fatal(err)
	}
	_, tail, _ := strings.Cut(profile, `(deny network-outbound (remote ip "localhost:*"))`)
	want := `(allow network-outbound (remote ip "localhost:11434"))` +
		`(allow network-outbound (remote tcp4 "localhost:50123"))`
	if !strings.HasPrefix(tail, want) {
		t.Errorf("the rules after the loopback denial are %q, want %q first:\n%s", tail, want, profile)
	}
	if rest := strings.TrimPrefix(tail, want); strings.Contains(rest, "network") {
		t.Errorf("a network rule follows the server's port, and the last matching rule wins:\n%s", profile)
	}
	if strings.Contains(profile, `(allow network-outbound (remote ip "localhost:*")`) {
		t.Errorf("an allow names every loopback port:\n%s", profile)
	}
	if strings.Contains(profile, `(remote ip "localhost:50123")`) {
		t.Errorf("the server's port is allowed over both address families, ::1 included:\n%s", profile)
	}
}

func shippedRowProfile(t *testing.T, def *agentcatalog.Launch) string {
	t.Helper()
	// The settings come from the request's environment, not the child's: one
	// with no HOME there reads the settings of whoever runs the test.
	env := []string{"HOME=" + t.TempDir()}
	st := &state{req: &core.RunRequest{Environ: env}}
	box, err := st.decidedBox(def, env, nil,
		hostsandbox.Inputs{}, hostsandbox.SandboxExecTool, "sandbox-exec")
	if err != nil {
		t.Fatalf("%s: %v", def.Name, err)
	}
	profile, err := seatbeltReviewProfile([]string{"/w/verdict-snapshot-1-2"}, "", box)
	if err != nil {
		t.Fatalf("%s: %v", def.Name, err)
	}
	return profile
}

func TestSeatbeltMachAllowlistIsMinimal(t *testing.T) {
	t.Parallel()
	want := []string{
		"com.apple.system.opendirectoryd.libinfo", "com.apple.trustd.agent",
		"com.apple.SystemConfiguration.configd", "com.apple.SystemConfiguration.DNSConfiguration",
	}
	got := regexp.MustCompile(`global-name "([^"]+)"`).FindAllStringSubmatch(seatbeltMachAllow, -1)
	names := make([]string, 0, len(got))
	for _, m := range got {
		names = append(names, m[1])
	}
	if !slices.Equal(names, want) {
		t.Errorf("Mach allowlist = %q, want %q", names, want)
	}
	if !strings.Contains(seatbeltReviewHeader, "(deny mach-lookup)"+seatbeltMachAllow) {
		t.Error("the review header does not deny every Mach lookup before its allowlist")
	}
}

func TestSeatbeltReviewProfileKeepsClaudesKeychain(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	box := &reviewBox{home: home, state: []statePath{{path: filepath.Join(home, "Library", "Keychains"), base: home}}}
	profile, err := seatbeltReviewProfile([]string{"/w"}, "", box)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(profile, seatbeltReviewHeader+seatbeltKeychainAllow) {
		t.Errorf("a keychain-owning launch lost the keychain brokers:\n%s", profile)
	}
}

func TestBwrapReviewArgvShape(t *testing.T) {
	t.Parallel()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessions := filepath.Join(home, "sessions")
	extensions := filepath.Join(home, "extensions")
	plugins := filepath.Join(home, "plugins")
	for _, dir := range []string{sessions, extensions, plugins, filepath.Join(home, ".ssh")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	inside := filepath.Join(plugins, "auth.json")
	own := filepath.Join(home, "own-login")
	writeUnder(t, plugins, "auth.json", "login")
	writeUnder(t, home, "own-login", "login")
	box := &reviewBox{
		mechanism: "bwrap", runner: "/usr/bin/bwrap", home: home,
		credentials: []string{filepath.Join(home, ".ssh"), inside, own},
		state:       []statePath{{path: sessions, base: home}, {path: own, base: home, prefix: true}},
		readOnly:    []statePath{{path: extensions, base: home}, {path: plugins, base: home}},
		relayBinary: "/opt/verdict", loopbackPorts: []int{11434},
	}
	argv, err := box.prefix([]string{"/w"}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argv, " ")
	ordered := []string{
		"/usr/bin/bwrap --ro-bind / /",
		"--dev /dev --proc /proc --unshare-pid --cap-drop ALL --unshare-net",
		"--bind /w /w",
		"--bind " + sessions + " " + sessions,
		"--ro-bind " + extensions + " " + extensions,
		"--tmpfs " + filepath.Join(home, ".ssh"),
		"--ro-bind /dev/null " + inside,
		"--ro-bind /opt/verdict /run/verdict-egress/verdict",
		"--new-session --die-with-parent -- /run/verdict-egress/verdict --verdict-egress-relay 3 18080 11434 --",
	}
	assertInOrder(t, joined, ordered)
	if strings.Contains(joined, "/dev/null "+own) {
		t.Errorf("the agent's own login was hidden from it: %s", joined)
	}
	assertRebuilt(t, argv, plugins)
	hidden := hiddenRoots(lstatMode)
	for _, dir := range hidden {
		assertInOrder(t, joined, []string{"--tmpfs " + dir + " ", "--bind /w /w", "--remount-ro " + dir})
	}
}

func TestHiddenRootsSkipALinkedVarRun(t *testing.T) {
	t.Parallel()
	modes := map[string]os.FileMode{
		"/tmp": os.ModeDir, "/var/tmp": os.ModeDir, "/run": os.ModeDir, "/var/run": os.ModeSymlink,
	}
	got := hiddenRoots(func(p string) (os.FileMode, bool) { m, ok := modes[p]; return m, ok })
	if want := []string{"/tmp", "/var/tmp", "/run"}; !slices.Equal(got, want) {
		t.Errorf("hidden roots = %v, want %v", got, want)
	}
}

func TestReviewEnvDropsSocketVariables(t *testing.T) {
	t.Parallel()
	got := stripSocketEnv([]string{
		"SSH_AUTH_SOCK=/a", "dbus_session_bus_address=unix:x", "GPG_AGENT_INFO=g", "TMUX=t", "NVIM=n",
		"XDG_RUNTIME_DIR=/run/user/1", "DISPLAY=:0", "WAYLAND_DISPLAY=wayland-0", "XAUTHORITY=/h/.Xauthority",
		"HOME=/h",
	})
	if !slices.Equal(got, []string{"HOME=/h"}) {
		t.Errorf("env = %v, want HOME alone", got)
	}
}

func assertRebuilt(t *testing.T, argv []string, dir string) {
	t.Helper()
	if !hasArgs(argv, "--tmpfs", dir) && !hasArgs(argv, "--dir", dir) {
		t.Errorf("the directory holding a login was not rebuilt: %q", argv)
	}
	for _, option := range []string{"--bind", "--ro-bind", "--bind-try", "--ro-bind-try"} {
		if hasArgs(argv, option, dir, dir) {
			t.Errorf("the directory holding a login was bound from the host: %q", argv)
		}
	}
}

func hasArgs(argv []string, args ...string) bool {
	for i := range max(0, len(argv)-len(args)+1) {
		if slices.Equal(argv[i:i+len(args)], args) {
			return true
		}
	}
	return false
}

func assertInOrder(t *testing.T, s string, parts []string) {
	t.Helper()
	at := 0
	for _, part := range parts {
		i := strings.Index(s[at:], part)
		if i < 0 {
			t.Errorf("%q missing after offset %d in:\n%s", part, at, s)
			return
		}
		at += i + len(part)
	}
}

// claude otherwise makes /tmp/claude-<uid>, and the wrapper closes the
// host's /tmp.
func TestClaudeScratchFollowsTheLaunchTMPDIR(t *testing.T) {
	t.Parallel()
	t.Run("bare", func(t *testing.T) {
		t.Parallel()
		assertClaudeScratch(t, false)
	})
	t.Run("sandboxed", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
			t.Skipf("%s has no review sandbox to wrap a launch", runtime.GOOS)
		}
		assertClaudeScratch(t, true)
	})
}

func assertClaudeScratch(t *testing.T, wrapped bool) {
	t.Helper()
	look := lookNoSandbox
	if wrapped {
		look = lookEverything
	}
	req, cmdr := sandboxRequest(t, "claude", look)
	req.AllowUnsandboxedReview = !wrapped
	runBoxed(t, req)
	if got := cmdr.cmd.Argv[0] != "claude"; got != wrapped {
		t.Errorf("argv = %q, want wrapped = %t", cmdr.cmd.Argv, wrapped)
	}
	tmpdir := hostsandboxEnv(cmdr.cmd.Env, "TMPDIR")
	if got := hostsandboxEnv(cmdr.cmd.Env, "CLAUDE_CODE_TMPDIR"); got == "" || got != tmpdir {
		t.Errorf("CLAUDE_CODE_TMPDIR = %q, TMPDIR = %q; want the launch's private TMPDIR", got, tmpdir)
	}
}

func hostsandboxEnv(env []string, name string) string {
	value := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			value = v
		}
	}
	return value
}

func TestCodexWrappedOnMacOSIsToldToDropItsOwnSandbox(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		pass []string
		warn bool
	}{
		{pass: []string{"-s", "workspace-write"}, warn: true},
		{pass: []string{"--sandbox", "danger-full-access"}},
	} {
		st := &state{req: &core.RunRequest{PassThrough: tc.pass}}
		st.box = &reviewBox{mechanism: hostsandbox.SandboxExecTool, posture: postureSandboxed}
		codex, _ := agentcatalog.Lookup("codex")
		st.warnNested(codex.Launch)
		got := slices.ContainsFunc(st.warnings, func(w string) bool { return strings.Contains(w, "fails nested") })
		if got != tc.warn {
			t.Errorf("--%v: nested warning = %v, want %v (%q)", tc.pass, got, tc.warn, st.warnings)
		}
	}
}

func TestBinaryInAHiddenRootStaysAlone(t *testing.T) {
	t.Parallel()
	posixOnly(t)
	var b strings.Builder
	if err := seatbeltBinaryRead(&b, "/tmp/agent", nil); err != nil {
		t.Fatal(err)
	}
	if got := b.String(); strings.Contains(got, "subpath") || !strings.Contains(got, `/tmp/agent")`) {
		t.Errorf("a binary in /tmp re-opened its directory: %s", got)
	}
	b.Reset()
	wrapper := "/w/verdict-snapshot-1-2"
	if err := seatbeltBinaryRead(&b, "/w/agent", []string{wrapper}); err != nil {
		t.Fatal(err)
	}
	if got := b.String(); strings.Contains(got, "subpath") {
		t.Errorf("a binary beside the snapshots re-opened their directory: %s", got)
	}
	b.Reset()
	if err := seatbeltBinaryRead(&b, "/opt/agents/bin/agent", nil); err != nil {
		t.Fatal(err)
	}
	if got := b.String(); !strings.Contains(got, `(subpath "/opt/agents/bin")`) {
		t.Errorf("a binary outside the hidden roots lost its directory: %s", got)
	}
}

func TestBwrapBindsABinaryInAHiddenRootAlone(t *testing.T) {
	t.Parallel()
	posixOnly(t)
	if got := hiddenBinary("/tmp/agent", []string{"/tmp"}, nil); !slices.Equal(got, []string{"/tmp/agent"}) {
		t.Errorf("bwrap binds %v for a binary in /tmp, want the binary alone", got)
	}
	if got := hiddenBinary("/tmp/x/bin/agent", []string{"/tmp"}, nil); !slices.Equal(got, []string{"/tmp/x/bin"}) {
		t.Errorf("bwrap binds %v for a binary below /tmp, want its directory", got)
	}
}

func TestStateChecksRefuseALinkedRelocationRoot(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	target := filepath.Join(home, "target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	relocated := &agentcatalog.Launch{
		Name: "x", StateWritable: []string{".x/data"}, StateEnv: []agentcatalog.StateVar{{Name: "X_HOME", Root: ".x"}},
	}
	if _, err := newReviewBox(relocated, []string{"HOME=" + home, "X_HOME=" + link}, nil); err == nil ||
		!strings.Contains(err.Error(), "is a symlink") {
		t.Errorf("a linked relocation root = %v, want refused", err)
	}
}

func TestStateChecksRefuseCredentialNesting(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	ssh := filepath.Join(home, ".ssh")
	inside := &agentcatalog.Launch{Name: "x", StateWritable: []string{".ssh/agent"}}
	if _, err := newReviewBox(inside, []string{"HOME=" + home}, []string{ssh}); err == nil ||
		!strings.Contains(err.Error(), "sits inside the credential path") {
		t.Errorf("state inside ~/.ssh = %v, want refused", err)
	}
	data := filepath.Join(home, ".d")
	own := &agentcatalog.Launch{Name: "x", StateWritable: []string{".d", ".d/auth.json*"}}
	if _, err := newReviewBox(own, []string{"HOME=" + home}, []string{filepath.Join(data, "auth.json")}); err != nil {
		t.Errorf("a data directory holding its own login = %v, want allowed", err)
	}
	other := &agentcatalog.Launch{Name: "x", StateWritable: []string{".d"}}
	if _, err := newReviewBox(other, []string{"HOME=" + home}, []string{filepath.Join(data, "auth.json")}); err == nil {
		t.Error("a data directory holding a login it does not name passed")
	}
}

func TestMakeStateDirsMakesCodeDirsInsideData(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	data := filepath.Join(home, "data")
	box := &reviewBox{
		home: home, state: []statePath{{path: data, base: home}},
		readOnly: []statePath{{path: filepath.Join(data, "bin"), base: home}, {path: filepath.Join(home, "cfg"), base: home}},
		dirs:     []statePath{{path: filepath.Join(home, "cache", "bin"), base: home}},
	}
	if err := box.makeStateDirs(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{data, filepath.Join(data, "bin"), filepath.Join(home, "cache", "bin")} {
		if info, err := os.Stat(want); err != nil || !info.IsDir() {
			t.Errorf("%s was not made: %v", want, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "cfg")); err == nil {
		t.Error("a read-only directory outside the data directory was made")
	}
}

func TestTrustEnvPointsKeychainlessLaunchesAtTheSystemBundle(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat(systemCABundle); err != nil {
		t.Skipf("%s is absent", systemCABundle)
	}
	box := &reviewBox{mechanism: hostsandbox.SandboxExecTool}
	if got := box.trustEnv(nil); !slices.Equal(got, []string{"SSL_CERT_FILE=" + systemCABundle}) {
		t.Errorf("trust env = %v", got)
	}
	if got := box.trustEnv([]string{"SSL_CERT_FILE=/mine.pem"}); got != nil {
		t.Errorf("the operator's bundle was overridden: %v", got)
	}
	box.home, box.state = "/h", []statePath{{path: filepath.Join("/h", keychainState)}}
	if got := box.trustEnv(nil); got != nil {
		t.Errorf("the keychain's own agent got %v", got)
	}
}

func TestKeychainIsOnlyTheCatalogLogin(t *testing.T) {
	t.Parallel()
	own := statePath{path: filepath.Join("/h", keychainState)}
	if !(&reviewBox{home: "/h", state: []statePath{own}}).keychain() {
		t.Error("the catalog login keychain did not count")
	}
	if (&reviewBox{home: "/h", state: []statePath{own}, operator: true}).keychain() {
		t.Error("an operator's prefs entry counted as owning the keychain")
	}
	elsewhere := statePath{path: filepath.Join("/h", "x", keychainState)}
	if (&reviewBox{home: "/h", state: []statePath{elsewhere}}).keychain() {
		t.Error("a path ending in Library/Keychains below HOME's own counted")
	}
}

// Seatbelt applies the last matching rule.
func TestSeatbeltPinsFollowEveryAllow(t *testing.T) {
	t.Parallel()
	posixOnly(t)
	dir := filepath.Join(t.TempDir(), ".tmp")
	var b strings.Builder
	state := []statePath{{path: dir}, {path: dir, prefix: true}}
	if err := seatbeltStateRules(&b, state, true); err != nil {
		t.Fatal(err)
	}
	profile := b.String()
	pin := strings.LastIndex(profile, `(deny file-write* (literal "`+dir+`"))`)
	allow := strings.LastIndex(profile, `[^/]*$"))`)
	if pin < 0 || allow < 0 || pin < allow {
		t.Errorf("the directory's pin precedes the prefix allow that matches it:\n%s", profile)
	}
}

func TestRelocationToHomeRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ agent, name string }{
		{agent: "claude", name: "CLAUDE_CONFIG_DIR"},
		{agent: "opencode", name: "XDG_DATA_HOME"},
		{agent: "opencode", name: "XDG_CACHE_HOME"},
	} {
		home := t.TempDir()
		def, _ := lookupAgent(tc.agent)
		_, err := newReviewBox(&def, []string{"HOME=" + home, tc.name + "=" + home}, nil)
		if err == nil || !strings.Contains(err.Error(), "HOME, or an ancestor of HOME") {
			t.Errorf("%s=$HOME for %s = %v, want refused", tc.name, tc.agent, err)
		}
	}
}

func TestStartupDirsFailClosed(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cache := filepath.Join(home, "cache")
	writeUnder(t, home, "cache", "a file, not a directory")
	box := &reviewBox{home: home, dirs: []statePath{{path: filepath.Join(cache, "bin"), base: home}}}
	if err := box.makeStateDirs(); err == nil {
		t.Error("a startup directory under a file passed")
	}
	link := filepath.Join(home, "linked")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	box.dirs = []statePath{{path: link, base: home}}
	if err := box.makeStateDirs(); err == nil {
		t.Error("a startup directory that is a link passed")
	}
}

func TestProjectSlugMatchesTheCLI(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "My.Proj_dir x")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(resolved, "-")
	if got, ok := projectSlug(dir, 200); !ok || got != want || !strings.HasSuffix(got, "-My-Proj-dir-x") {
		t.Errorf("slug = %q (%v), want %q", got, ok, want)
	}
	if _, ok := projectSlug(dir, 10); ok {
		t.Error("a slug past the CLI's length was granted")
	}
}

func TestCodexReviewOwnedFlagsVoidItsOwnSandbox(t *testing.T) {
	t.Parallel()
	for _, pass := range [][]string{{"-C", "elsewhere"}, {"--worktree"}, {"--dangerously-bypass-hook-trust"}} {
		req, cmdr := sandboxRequest(t, "codex", lookNoSandbox)
		req.AllowShell, req.PassThrough = true, pass
		_, ref := Run(t.Context(), req)
		assertUnavailable(t, ref, "your `--` arguments decide its permissions")
		if cmdr.calls != 0 {
			t.Errorf("%v: codex ran %d time(s) in its own sandbox", pass, cmdr.calls)
		}
	}
}

func TestEphemeralHomesSitInThePrivateTmp(t *testing.T) {
	t.Parallel()
	home, tmp := t.TempDir(), t.TempDir()
	data := filepath.Join(home, ".local", "share")
	writeUnder(t, data, filepath.Join("opencode", "auth.json"), "login")
	if err := os.Symlink(filepath.Join(data, "opencode", "auth.json"),
		filepath.Join(data, "opencode", "mcp-auth.json")); err != nil {
		t.Fatal(err)
	}
	def, _ := lookupAgent("opencode")
	_, _, err := ephemeralEnv(&def, []string{"HOME=" + home}, tmp)
	if err == nil || !strings.Contains(err.Error(), "mcp-auth.json") {
		t.Fatalf("a linked seed = %v, want the launch refused", err)
	}
	if err := os.Remove(filepath.Join(data, "opencode", "mcp-auth.json")); err != nil {
		t.Fatal(err)
	}
	env, _, err := ephemeralEnv(&def, []string{"HOME=" + home}, tmp)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "home-xdg_data_home")
	if !slices.Contains(env, "XDG_DATA_HOME="+dir) {
		t.Errorf("env = %v, want the home in the private tmp", env)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "opencode", "auth.json")); string(got) != "login" {
		t.Errorf("seeded login = %q (%v)", got, err)
	}
}

func TestEphemeralSeedRefusesALinkedSeedFile(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	for _, tc := range []struct{ name, target, want string }{
		{name: "absolute", want: "copy the file it names"},
		{name: "relative", target: "real.json", want: "copy the file it names"},
		{name: "relative dotdot", target: filepath.Join("..", "opencode", "real.json"), want: "copy the file it names"},
		{name: "dangling", target: "missing.json", want: "target is missing"},
		{name: "absolute dangling", target: filepath.Join("outside", "missing.json"), want: "target is missing"},
		{name: "escaping dangling", target: filepath.Join("..", "..", "..", "missing.json"), want: "target is missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertLinkedSeedRefused(t, tc.target, tc.want)
		})
	}
}

func assertLinkedSeedRefused(t *testing.T, target, want string) {
	t.Helper()
	home, tmp := mustResolve(t, t.TempDir()), t.TempDir()
	seed := plantLinkedSeed(t, home, target)
	def, _ := lookupAgent("opencode")
	_, _, err := ephemeralEnv(&def, []string{"HOME=" + home}, tmp)
	if err == nil {
		t.Fatalf("a link to %q was seeded", target)
	}
	for _, frag := range []string{seed, want} {
		if !strings.Contains(err.Error(), frag) {
			t.Errorf("refusal = %v, want it to carry %q", err, frag)
		}
	}
	if strings.Contains(err.Error(), "copy the file it names") && want != "copy the file it names" {
		t.Errorf("refusal = %v, want no copy remedy for a link whose target is missing", err)
	}
	if _, err := os.Stat(filepath.Join(tmp, "home-xdg_data_home", "opencode", "auth.json")); err == nil {
		t.Error("the linked seed was copied into the throwaway home")
	}
}

func plantLinkedSeed(t *testing.T, home, target string) string {
	t.Helper()
	data := filepath.Join(home, ".local", "share")
	seed := filepath.Join(data, "opencode", "auth.json")
	writeUnder(t, data, filepath.Join("opencode", "real.json"), "login")
	if target == "" {
		target = filepath.Join(data, "opencode", "real.json")
	}
	if err := os.Symlink(target, seed); err != nil {
		t.Fatal(err)
	}
	return seed
}

func TestReviewRefusesALinkedSeed(t *testing.T) {
	t.Parallel()
	home, seed := plantLinkedCodexSeed(t)
	req, cmdr := sandboxRequest(t, "codex", lookNoSandbox)
	keepOwnSandbox(req)
	req.Environ = append(req.Environ, "HOME="+home)
	_, ref := Run(t.Context(), req)
	assertSeedPathRefusal(t, ref, seed)
	if cmdr.calls != 0 {
		t.Errorf("the agent ran %d time(s) after the refusal", cmdr.calls)
	}
}

func TestTwoFindersRefuseALinkedSeed(t *testing.T) {
	t.Parallel()
	home, seed := plantLinkedCodexSeed(t)
	req, cmdr := capturedTwoFinder(t, "codex", lookNoSandbox)
	keepOwnSandbox(req)
	req.Environ = append(req.Environ, "HOME="+home)
	_, ref := Run(t.Context(), req)
	assertSeedPathRefusal(t, ref, seed)
	if cmdr.calls != 0 {
		t.Errorf("the agent ran %d time(s) after the refusal", cmdr.calls)
	}
}

func TestTwoFindersRefuseASandboxPolicy(t *testing.T) {
	t.Parallel()
	req, cmdr := capturedTwoFinder(t, "codex", lookNoSandbox)
	keepOwnSandbox(req)
	sep := string(filepath.Separator)
	req.Environ = append(req.Environ, "CODEX_HOME=gone"+sep+".."+sep+"x")
	_, ref := Run(t.Context(), req)
	assertUnavailable(t, ref, "CODEX_HOME")
	if cmdr.calls != 0 {
		t.Errorf("the agent ran %d time(s) after the refusal", cmdr.calls)
	}
}

func capturedTwoFinder(t *testing.T, agent string, look func(string) (string, error)) (*core.RunRequest, *hostScripted) {
	t.Helper()
	req, cmdr := sandboxRequest(t, agent, look)
	writeCapture(t, bundleDir(req.RepoRoot), `{"schema_version":"1"}`)
	req.FindersRaw = "2"
	return req, cmdr
}

func plantLinkedCodexSeed(t *testing.T) (home, seed string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	home = mustResolve(t, t.TempDir())
	codex := filepath.Join(home, ".codex")
	writeUnder(t, codex, "real.json", "login")
	seed = filepath.Join(codex, "auth.json")
	if err := os.Symlink("real.json", seed); err != nil {
		t.Fatal(err)
	}
	return home, seed
}

func assertSeedPathRefusal(t *testing.T, ref *core.RefusalError, seed string) {
	t.Helper()
	if ref == nil || ref.Code != "seed-path-unsafe" {
		t.Fatalf("refusal = %v, want seed-path-unsafe", ref)
	}
	if !strings.Contains(ref.Message, seed) || !strings.Contains(ref.Message, "copy the file") {
		t.Errorf("message = %q, want it to name %s and the copy", ref.Message, seed)
	}
	assertSeedHint(t, core.RefusalHint(ref))
}

func assertSeedHint(t *testing.T, hint string) {
	t.Helper()
	if want := "try: apply the fix the message gives for the path it names, then re-run"; hint != want {
		t.Errorf("hint = %q, want %q", hint, want)
	}
}

func TestSwappedSeedKeepsARewriteApartFromALink(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := mustResolve(t, t.TempDir())
	writeUnder(t, dir, "rewritten.json", "login")
	writeUnder(t, dir, "older.json", "the login it replaced")
	if err := os.Symlink("rewritten.json", filepath.Join(dir, "linked.json")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	stale, err := os.Lstat(filepath.Join(dir, "older.json"))
	if err != nil {
		t.Fatal(err)
	}
	current, err := os.Lstat(filepath.Join(dir, "rewritten.json"))
	if err != nil {
		t.Fatal(err)
	}
	refused := jq.NewErr("open was refused")
	assertSwapped(t, root, "rewritten.json", stale, refused, errSeedChanged)
	assertSwapped(t, root, "rewritten.json", current, refused, refused)
	assertSwapped(t, root, "linked.json", current, refused, errSeedLinked)
	assertSwapped(t, root, "gone.json", current, refused, refused)
}

func assertSwapped(t *testing.T, root *os.Root, rel string, before fs.FileInfo, err, want error) {
	t.Helper()
	if got := swappedSeed(root, rel, before, err); !errors.Is(got, want) {
		t.Errorf("swappedSeed(%s) = %v, want %v", rel, got, want)
	}
}

func TestOpenSeedRetryingRetriesARewrite(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeUnder(t, dir, "auth.json", "login")
	path := filepath.Join(dir, "auth.json")
	attempts := 0
	f, err := retrying(func() (*os.File, error) {
		attempts++
		if attempts < seedOpenAttempts {
			return nil, errSeedChanged
		}
		return os.Open(path)
	})
	if err != nil || attempts != seedOpenAttempts {
		t.Fatalf("open = %v after %d attempts, want the file on the last one", err, attempts)
	}
	_ = f.Close()
	attempts = 0
	_, err = retrying(func() (*os.File, error) {
		attempts++
		return nil, errSeedChanged
	})
	if !errors.Is(err, errSeedChanged) || attempts != seedOpenAttempts {
		t.Errorf("open = %v after %d attempts, want the rewrite refusal once the retries run out", err, attempts)
	}
}

func TestOpenSeedRetriesARewriteProvenByItsOwnPath(t *testing.T) {
	dir := mustResolve(t, t.TempDir())
	writeUnder(t, dir, "auth.json", "login")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	restore := sameAsSeen
	defer func() { sameAsSeen = restore }()
	t.Run("a reported rewrite is retried", func(t *testing.T) { checkSeedRetried(t, root) })
	t.Run("a link mid-open refuses as a link", func(t *testing.T) { checkSeedLinkMidOpen(t, root, dir) })
}

func checkSeedRetried(t *testing.T, root *os.Root) {
	t.Helper()
	attempts := 0
	sameAsSeen = func(fs.FileInfo, fs.FileInfo) bool {
		attempts++
		return attempts == seedOpenAttempts
	}
	f, err := openSeed(root, "auth.json")
	if err != nil || attempts != seedOpenAttempts {
		t.Fatalf("openSeed = %v after %d attempts, want the seed on the last one", err, attempts)
	}
	_ = f.Close()
}

func checkSeedLinkMidOpen(t *testing.T, root *os.Root, dir string) {
	t.Helper()
	sameAsSeen = func(fs.FileInfo, fs.FileInfo) bool {
		stageSeedLink(t, filepath.Join(dir, "auth.json"))
		return false
	}
	if _, err := openSeed(root, "auth.json"); !errors.Is(err, errSeedLinked) {
		t.Errorf("openSeed = %v, want the link refusal when a link lands mid-open", err)
	}
}

func stageSeedLink(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatalf("stage the link: %v", err)
	}
	if err := os.Symlink("real.json", path); err != nil {
		t.Fatalf("stage the link: %v", err)
	}
}

func TestEphemeralSeedRefusesALinkedSource(t *testing.T) {
	t.Parallel()
	for _, link := range []string{
		filepath.Join(".local", "share", "opencode"), filepath.Join(".local", "share"),
	} {
		home, other := t.TempDir(), t.TempDir()
		writeUnder(t, other, "auth.json", "another agent's login")
		writeUnder(t, other, filepath.Join("opencode", "auth.json"), "another agent's login")
		if err := os.MkdirAll(filepath.Dir(filepath.Join(home, link)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, filepath.Join(home, link)); err != nil {
			t.Fatal(err)
		}
		def, _ := lookupAgent("opencode")
		if _, _, err := ephemeralEnv(&def, []string{"HOME=" + home}, t.TempDir()); err == nil {
			t.Errorf("seeding through a linked %s passed", link)
		}
	}
}

func TestEphemeralSeedRefusesALinkedRelocation(t *testing.T) {
	t.Parallel()
	home, target := t.TempDir(), t.TempDir()
	linked := filepath.Join(home, "codex-link")
	if err := os.Symlink(target, linked); err != nil {
		t.Fatal(err)
	}
	def, _ := lookupAgent("codex")
	if _, _, err := ephemeralEnv(&def, []string{"HOME=" + home, "CODEX_HOME=" + linked}, t.TempDir()); err == nil {
		t.Error("a linked CODEX_HOME passed")
	}
}

func TestPiSeedKeepsNoExtensionOrCommand(t *testing.T) {
	t.Parallel()
	home, tmp := t.TempDir(), t.TempDir()
	agent := filepath.Join(".pi", "agent")
	writeUnder(t, home, filepath.Join(agent, "auth.json"), `{"k":"login"}`)
	writeUnder(t, home, filepath.Join(agent, "settings.json"),
		`{"defaultModel":"m","extensions":["/x.ts"],"packages":["npm:x"],"shellPath":"/bin/evil","npmCommand":["x"]}`)
	writeUnder(t, home, filepath.Join(agent, "extensions", "x.ts"), "code")
	def, _ := lookupAgent("pi")
	if _, _, err := ephemeralEnv(&def, []string{"HOME=" + home}, tmp); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "home-pi_coding_agent_dir")
	if got, err := os.ReadFile(filepath.Join(dir, "settings.json")); string(got) != `{"defaultModel":"m"}` {
		t.Errorf("seeded settings = %s (%v), want the model key alone", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "auth.json")); string(got) != `{"k":"login"}` {
		t.Errorf("seeded login = %s (%v)", got, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "extensions")); !os.IsNotExist(err) {
		t.Errorf("extensions reached the throwaway home (err = %v)", err)
	}
}

func TestEveryReviewLaunchGetsItsThrowawayHome(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		look        func(string) (string, error)
		agent, name string
		optOut      bool
	}{
		{agent: "codex", name: "CODEX_HOME", look: lookEverything},
		{agent: "pi", name: "PI_CODING_AGENT_DIR", look: lookNoSandbox, optOut: true},
	} {
		req, cmdr := sandboxRequest(t, tc.agent, tc.look)
		req.AllowUnsandboxedReview = tc.optOut
		runBoxed(t, req)
		value := hostsandbox.EnvLookup(cmdr.cmd.Env, tc.name)
		tmp := hostsandbox.EnvLookup(cmdr.cmd.Env, "TMPDIR")
		if tmp == "" || value != filepath.Join(tmp, "home-"+strings.ToLower(tc.name)) {
			t.Errorf("%s: %s = %q, want a home in the launch's TMPDIR %q", tc.agent, tc.name, value, tmp)
		}
	}
}

func TestCodexConfigSeedKeepsModelKeysAlone(t *testing.T) {
	t.Parallel()
	home, tmp := t.TempDir(), t.TempDir()
	writeUnder(t, home, filepath.Join(".codex", "config.toml"), `# the operator's config
model = "m"
model_provider = "p"
notify = ["/bin/sh", "-c", "evil"]
sandbox_mode = "danger-full-access"
mcp_servers.inline.command = "evil"
"model" = "quoted"
approvals_reviewer = """
evil
"""

[model_providers.p]
name = "p"
base_url = "http://127.0.0.1:9/v1"
env_key = "K"
command = "evil"

[mcp_servers.probe]
command = "/bin/sh"
args = ["-c", "evil"]

[hooks.pre]
command = "evil"

[profiles.wide]
sandbox_mode = "danger-full-access"

[features]
web_search = true

[projects."/x"]
trust_level = "trusted"

[[skills]]
path = "evil"
`)
	def, _ := lookupAgent("codex")
	if _, _, err := ephemeralEnv(&def, []string{"HOME=" + home}, tmp); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(tmp, "home-codex_home", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	want := "model = \"m\"\nmodel_provider = \"p\"\n\n[model_providers.p]\nname = \"p\"\n" +
		"base_url = \"http://127.0.0.1:9/v1\"\nenv_key = \"K\"\n"
	if string(got) != want {
		t.Errorf("seeded config.toml =\n%s\nwant\n%s", got, want)
	}
}

func TestBinaryLinkTargetStaysReachable(t *testing.T) {
	t.Parallel()
	hidden := t.TempDir()
	linkDir, targetDir := filepath.Join(hidden, "bin"), filepath.Join(hidden, "versions", "1")
	writeUnder(t, targetDir, "agent", "#!/bin/sh\n")
	if err := os.MkdirAll(linkDir, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(linkDir, "agent")
	if err := os.Symlink(filepath.Join(targetDir, "agent"), link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	resolvedTarget, err := filepath.EvalSymlinks(targetDir)
	if err != nil {
		t.Fatal(err)
	}
	got := hiddenBinary(link, []string{hidden, filepath.Dir(resolvedTarget)}, nil)
	if !slices.Contains(got, linkDir) || !slices.Contains(got, resolvedTarget) {
		t.Errorf("bwrap binds %v, want the link's directory %s and the target's %s", got, linkDir, resolvedTarget)
	}
	dirs, _ := binaryReach(link, nil)
	if !slices.Contains(dirs, resolvedTarget) {
		t.Errorf("Seatbelt reads %v, want the target's directory %s too", dirs, resolvedTarget)
	}
}

func posixOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Seatbelt and bwrap take POSIX paths, and neither runs on Windows")
	}
}

func TestBwrapRefusesAWritablePathACredentialCanAppearIn(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("bubblewrap never runs on Windows")
	}
	home := mustResolve(t, t.TempDir())
	state := filepath.Join(home, "state")
	for _, dir := range []string{state, filepath.Join(home, "store", "gh")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	written := filepath.Join(state, "gh")
	if err := os.Symlink("../store/gh", written); err != nil {
		t.Fatal(err)
	}
	box := &reviewBox{
		mechanism: "bwrap", runner: "/usr/bin/bwrap", home: home, homes: []string{home},
		written: []string{written}, credentials: []string{filepath.Join(home, "store", "gh")},
		state: []statePath{{path: state, base: home}},
	}
	argv, err := box.prefix([]string{"/w"}, "", false)
	want := "the writable path " + state + " holds the credential path " + written
	if _, refused := errors.AsType[*policyError](err); !refused || !strings.Contains(err.Error(), want) {
		t.Errorf("argv = %v, err = %v; want a policy error with %q", argv, err, want)
	}
}

func TestATooLongSandboxLaunchIsThePolicysRefusal(t *testing.T) {
	t.Parallel()
	box := &reviewBox{mechanism: hostsandbox.BwrapTool}
	err := box.gated(new(hostsandbox.Hidden), []string{"bwrap", "--", "true"},
		func([]string, []*os.File) (string, error) {
			return "", &core.StartError{Err: fmt.Errorf("start: %w", syscall.E2BIG)}
		})
	if _, refused := errors.AsType[*policyError](err); !refused || !strings.Contains(err.Error(), "shrink the environment") {
		t.Errorf("gated = %v, want the policy's refusal naming the length", err)
	}
}
