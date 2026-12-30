package run

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
)

type argvSpy struct {
	inner core.Commander
	argvs [][]string
	mu    sync.Mutex
}

// Run implements core.Commander.
func (s *argvSpy) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	s.mu.Lock()
	s.argvs = append(s.argvs, slices.Clone(cmd.Argv))
	s.mu.Unlock()
	return s.inner.Run(ctx, cmd)
}

func (s *argvSpy) seen() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.argvs)
}

const discoveryFlag = "--disallowedTools=Bash,PowerShell,LSP,WebFetch,WebSearch"

const (
	settingsFlag = "--setting-sources=user"
	mcpFlag      = "--strict-mcp-config"
	modeFlag     = "--permission-mode"
	modeDefault  = "default"
)

func TestDiscoveryLaunchesCarryTheRowRestriction(t *testing.T) {
	t.Parallel()
	argvs := spawnedArgvs(t, "", false)
	if len(argvs) != 4 {
		t.Fatalf("spawned %d processes, want the two finders and two crosses", len(argvs))
	}
	for _, argv := range argvs {
		assertRestrictedArgv(t, argv)
	}
}

func assertRestrictedArgv(t *testing.T, argv []string) {
	t.Helper()
	if want := []string{"claude", "-p", "--output-format", "json", discoveryFlag, settingsFlag, mcpFlag, modeFlag, modeDefault}; !slices.Equal(argv[:9], want) {
		t.Errorf("argv = %q, want the prefix %q", argv, want)
	}
	if n := countArg(argv, discoveryFlag); n != 1 {
		t.Errorf("argv = %q carries the restriction %d times, want exactly one", argv, n)
	}
	if strings.Contains(argv[len(argv)-1], discoveryFlag) {
		t.Errorf("the restriction landed inside the directive: %q", argv[len(argv)-1])
	}
}

func spawnedArgvs(t *testing.T, passthrough string, allowShell bool) [][]string {
	t.Helper()
	req, phases := coordinatorFixture(t)
	req.FindersRaw = "2"
	req.AllowShell = allowShell
	if passthrough != "" {
		req.PassThrough = []string{"--allowedTools", passthrough}
	}
	spy := &argvSpy{inner: phases}
	req.Commander = spy
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("run refused: %v", ref)
	}
	return spy.seen()
}

func TestAllowShellOmitsTheRestriction(t *testing.T) {
	t.Parallel()
	for _, argv := range spawnedArgvs(t, "", true) {
		if want := []string{"claude", "-p"}; !slices.Equal(argv[:2], want) {
			t.Errorf("argv = %q, want the prefix %q", argv, want)
		}
		if slices.Contains(argv, discoveryFlag) {
			t.Errorf("--allow-shell argv still carries %q: %q", discoveryFlag, argv)
		}
		assertReviewFlags(t, argv)
	}
}

func assertReviewFlags(t *testing.T, argv []string) {
	t.Helper()
	if !slices.Contains(argv, settingsFlag) || !slices.Contains(argv, mcpFlag) {
		t.Errorf("argv %q dropped the review flags %q and %q", argv, settingsFlag, mcpFlag)
	}
}

func TestPassThroughAllowListKeepsTheRestriction(t *testing.T) {
	t.Parallel()
	for _, argv := range spawnedArgvs(t, "Read,Write", false) {
		if n := countArg(argv, discoveryFlag); n != 1 {
			t.Errorf("argv = %q carries the restriction %d times, want once", argv, n)
		}
		if n := countArg(argv, "--allowedTools"); n != 1 {
			t.Errorf("argv = %q carries --allowedTools %d times, want once", argv, n)
		}
	}
}

func countArg(argv []string, want string) int {
	count := 0
	for _, arg := range argv {
		if arg == want {
			count++
		}
	}
	return count
}

func TestDiscoveryRestrictionResolution(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		row  string
		want []string
	}{
		{name: "claude default", row: "claude", want: []string{"--disallowedTools=Bash,PowerShell,LSP,WebFetch,WebSearch"}},
		{name: "bob default", row: "bob", want: []string{"--disable-tool-groups", "execute,mcp"}},
		{name: "pi default", row: "pi", want: []string{"--exclude-tools", "bash,powershell"}},
		{name: "row with no documented flag", row: "codex"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			checkRestriction(t, launchRow(t, tc.row), false, tc.want)
		})
	}
	checkRestriction(t, launchRow(t, "claude"), true, nil)
}

func TestOwnedFlagRefusesEverySpelling(t *testing.T) {
	t.Parallel()
	pi, bob, claude := launchRow(t, "pi"), launchRow(t, "bob"), launchRow(t, "claude")
	for _, tc := range []struct {
		def        *agentcatalog.Launch
		want       string
		pass       []string
		allowShell bool
	}{
		{def: pi, pass: []string{"--exclude-tools", "markdown"}, want: "--exclude-tools"},
		{def: pi, pass: []string{"--exclude-tools=markdown"}, want: "--exclude-tools=markdown"},
		{def: pi, pass: []string{"--model", "m", "-xt=grep"}, want: "-xt=grep"},
		{def: pi, pass: []string{"--", "--exclude-tools", "markdown"}, want: "--exclude-tools"},
		{def: pi, pass: []string{"--append-system-prompt", "--exclude-tools", "markdown"}, want: "--exclude-tools"},
		{def: pi, pass: []string{"--append-system-prompt=use --exclude-tools x"}, want: "--append-system-prompt=use --exclude-tools x"},
		{def: bob, pass: []string{"--disable-tool-groups", "mcp"}, want: "--disable-tool-groups"},
		{def: pi, pass: []string{"--exclude-tools", "markdown"}, allowShell: true},
		{def: pi, pass: []string{"--model", "m", "--tools", "+codemode"}},
		{def: claude, pass: []string{"--disallowedTools", "WebFetch", "--tools", "Bash"}},
	} {
		if got := ownedFlagArg(tc.def, tc.pass, tc.allowShell); got != tc.want {
			t.Errorf("%s %q (allow-shell %v) = %q, want %q", tc.def.Name, tc.pass, tc.allowShell, got, tc.want)
		}
	}
}

func TestRunRefusesAnOwnedDenialFlag(t *testing.T) {
	t.Parallel()
	for _, pass := range [][]string{
		{"--exclude-tools=markdown"},
		{"--", "--exclude-tools", "markdown"},
		{"--append-system-prompt", "--exclude-tools", "markdown"},
	} {
		root := fixtureRoot(t)
		cmdr := &scripted{}
		req := request(root, cmdr)
		req.Agent, req.PassThrough = "pi", pass
		if _, ref := Run(t.Context(), req); ref == nil || ref.Code != codeBadFlags {
			t.Errorf("pi %q: ref = %v, want bad-flags", pass, ref)
		}
		if cmdr.calls != 0 {
			t.Errorf("pi %q: spawns = %d, want none", pass, cmdr.calls)
		}
	}
}

func TestToolSetLaunchesKeepTheShellDenial(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		agent string
		pass  []string
		deny  []string
	}{
		{agent: "claude", pass: []string{"--tools", "Bash,Edit"}, deny: []string{discoveryFlag}},
		{agent: "pi", pass: []string{"--tools", "+codemode"}, deny: []string{"--exclude-tools", "bash,powershell"}},
		{agent: "pi", pass: []string{"--tools", "-write"}, deny: []string{"--exclude-tools", "bash,powershell"}},
	} {
		root := fixtureRoot(t)
		dir := bundleDir(root)
		cmdr := &scripted{write: func() { writeReview(t, dir) }}
		req := request(root, cmdr)
		req.Agent, req.PassThrough = tc.agent, tc.pass
		if _, ref := Run(t.Context(), req); ref != nil {
			t.Fatalf("%s %q refused: %v", tc.agent, tc.pass, ref)
		}
		if argv := cmdr.cmd.Argv; !containsRun(argv, tc.deny) {
			t.Errorf("%s %q argv = %q, want the denial %q", tc.agent, tc.pass, argv[:len(argv)-1], tc.deny)
		}
	}
}

func containsRun(argv, want []string) bool {
	for i := 0; i+len(want) <= len(argv); i++ {
		if slices.Equal(argv[i:i+len(want)], want) {
			return true
		}
	}
	return false
}

func launchRow(t *testing.T, name string) *agentcatalog.Launch {
	t.Helper()
	row, ok := agentcatalog.Lookup(name)
	if !ok || row.Launch == nil {
		t.Fatalf("catalog lost %s", name)
	}
	return row.Launch
}

func checkRestriction(t *testing.T, def *agentcatalog.Launch, allowShell bool, want []string) {
	t.Helper()
	if got := discoveryRestriction(def, allowShell); !slices.Equal(got, want) {
		t.Fatalf("restriction = %q, want %q", got, want)
	}
}

func TestDrainLaunchCarriesTheRestriction(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	st := drainState(root, "7", "abc123")
	st.req.Now = time.Now
	args, ref := st.argsFor(launchRow(t, "claude"), filepath.Join(root, ".verdict", "state", "7"), 30)
	if ref != nil {
		t.Fatalf("drain args refused: %v", ref)
	}
	if want := []string{"claude", "-p", discoveryFlag, settingsFlag, mcpFlag, modeFlag, modeDefault}; !slices.Equal(args.argv[:7], want) {
		t.Errorf("drain argv = %q, want the prefix %q", args.argv, want)
	}
	if filepath.Base(args.abs) != drainFile {
		t.Errorf("drain artifact = %q, want %s", args.abs, drainFile)
	}
}

func TestRecordedArgvRedactsAfterTheRestriction(t *testing.T) {
	t.Parallel()
	req, phases := coordinatorFixture(t)
	req.FindersRaw = "2"
	req.PassThrough = []string{"--model", "opus", "--api-key", "sk-ant-0123456789abcdef"}
	req.Environ = []string{"ANTHROPIC_API_KEY=sk-ant-0123456789abcdef"}
	spy := &argvSpy{inner: phases}
	req.Commander = spy
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("run refused: %v", ref)
	}
	want := []string{
		"claude", "-p", "--output-format", "json", discoveryFlag, settingsFlag, mcpFlag, modeFlag, modeDefault,
		"--allowedTools=Edit(./.verdict/state/42/x-cross-2/**/*.json)",
		"--model", "opus", redactedValue, redactedValue, promptPlaceholder,
	}
	if shape := resp.Data.Argv; !slices.Equal(shape, want) {
		t.Fatalf("recorded argv = %q, want %q", shape, want)
	}
}

// SimulatesProcesses marks a test double: it starts no host process,
// so no review launch through it is OS-sandboxed.
func (*argvSpy) SimulatesProcesses() bool { return true }
