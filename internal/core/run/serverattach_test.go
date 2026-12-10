package run

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
)

// openCodeLaunch is the shipped opencode row.
func openCodeLaunch(t *testing.T) *agentcatalog.Launch {
	t.Helper()
	row, ok := agentcatalog.Lookup("opencode")
	if !ok || row.Launch == nil || row.Launch.Server == nil {
		t.Fatal("the shipped opencode row declares no server to attach to")
	}
	return row.Launch
}

// TestAttachArgvStartsTheServerThenTheClient pins the wrapper a macOS opencode
// launch runs, against literals: the server on the chosen port alone and
// bound to 127.0.0.1, kept alive by the stdin lease, waited for by its own
// readiness line, and the client pointed at that URL right after its
// subcommand, ahead of everything else the launch would have run.
func TestAttachArgvStartsTheServerThenTheClient(t *testing.T) {
	t.Parallel()
	posixOnly(t)
	argv := attachArgv(openCodeLaunch(t), []string{"/opt/agents/opencode", "run", "--format", "json", "the prompt"}, 50123)
	if len(argv) != 9 || argv[0] != "/bin/sh" || argv[1] != "-c" || argv[3] != "verdict-attach" {
		t.Fatalf("argv = %q, want /bin/sh -c <script> verdict-attach <bin> run --format json <prompt>", argv)
	}
	if want := []string{"/opt/agents/opencode", "run", "--format", "json", "the prompt"}; !slices.Equal(argv[4:], want) {
		t.Errorf("the script's own arguments = %q, want the launch's argv unchanged: %q", argv[4:], want)
	}
	assertAttachScript(t, argv[2])
}

// assertAttachScript checks the wrapper's text for the chosen port against
// literals, and that the shell parses it.
func assertAttachScript(t *testing.T, script string) {
	t.Helper()
	for _, want := range []string{
		`"$bin" 'serve' '--stdio' '--hostname' '127.0.0.1' '--port' 50123 <"$dir/stdin" 3>&- &`,
		`[ -e "$dir/exited" ] || kill "$(/bin/cat "$dir/pid" 2>/dev/null)" 2>/dev/null`,
		`/usr/bin/grep -qxF '{"url":"http://127.0.0.1:50123"}' "$dir/log"`,
		`"$bin" "$sub" '--server' 'http://127.0.0.1:50123' "$@" 3>&-`,
		`OPENCODE_PASSWORD="$pw"; export OPENCODE_PASSWORD`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("the script lacks %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "--port 0") {
		t.Errorf("the script lets the server choose its port:\n%s", script)
	}
	if out, err := exec.CommandContext(t.Context(), "/bin/sh", "-n", "-c", script).CombinedOutput(); err != nil {
		t.Errorf("the script does not parse: %v: %s", err, out)
	}
}

// TestAttachesServerOnlyUnderTheProfile proves when a launch runs its own
// server: under Seatbelt, for a row that declares one, and not when the
// operator's `--` tail already chooses a server (their own, behind the same
// loopback denial) or the box is Linux's, whose launch has a network of its
// own.
func TestAttachesServerOnlyUnderTheProfile(t *testing.T) {
	t.Parallel()
	posixOnly(t)
	opencode := openCodeLaunch(t)
	pi, _ := agentcatalog.Lookup("pi")
	for _, tc := range []struct {
		name      string
		def       *agentcatalog.Launch
		mechanism string
		pass      []string
		want      bool
	}{
		{name: "seatbelt", def: opencode, mechanism: hostsandbox.SandboxExecTool, want: true},
		{name: "bubblewrap", def: opencode, mechanism: hostsandbox.BwrapTool},
		{name: "row without a server", def: pi.Launch, mechanism: hostsandbox.SandboxExecTool},
		{name: "operator's server", def: opencode, mechanism: hostsandbox.SandboxExecTool, pass: []string{"--server", "http://127.0.0.1:4096"}},
		{name: "operator's server joined", def: opencode, mechanism: hostsandbox.SandboxExecTool, pass: []string{"--server=http://127.0.0.1:4096"}},
		{name: "operator's private server", def: opencode, mechanism: hostsandbox.SandboxExecTool, pass: []string{"--standalone"}},
		{name: "operator's model", def: opencode, mechanism: hostsandbox.SandboxExecTool, pass: []string{"--thinking"}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := &state{req: &core.RunRequest{PassThrough: tc.pass}}
			if got := st.attachesServer(&reviewBox{mechanism: tc.mechanism}, tc.def); got != tc.want {
				t.Errorf("attachesServer = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestServerAttachDeclaresWhatTheScriptNeeds keeps every row's server contract
// complete: a start ending in the port flag, one readiness line and one URL
// that each take the port, the client's flag, a credential variable, the
// client spellings the operator may not repeat, and a source.
func TestServerAttachDeclaresWhatTheScriptNeeds(t *testing.T) {
	t.Parallel()
	seen := 0
	for _, row := range agentcatalog.All() {
		if row.Launch != nil && row.Launch.Server != nil {
			seen++
			assertServerContract(t, row.Name, row.Launch.Server)
		}
	}
	if seen == 0 {
		t.Fatal("no shipped row declares a server to attach to")
	}
}

// assertServerContract checks one row's declared server.
func assertServerContract(t *testing.T, name string, srv *agentcatalog.ServerAttach) {
	t.Helper()
	if len(srv.Serve) == 0 || !strings.HasPrefix(srv.Serve[len(srv.Serve)-1], "--") {
		t.Errorf("%s: Serve = %q, want a start ending at the port flag", name, srv.Serve)
	}
	if strings.Count(srv.Ready, "%d") != 1 || strings.Count(srv.URL, "%d") != 1 {
		t.Errorf("%s: Ready %q and URL %q each want exactly one %%d for the port", name, srv.Ready, srv.URL)
	}
	if srv.Flag == "" || srv.Password == "" || !strings.HasPrefix(srv.Citation, "https://") {
		t.Errorf("%s: server contract is incomplete: %+v", name, *srv)
	}
	if !slices.Contains(srv.OwnedFlags, srv.Flag) {
		t.Errorf("%s: the client's flag %s is not among the operator's refused spellings %q", name, srv.Flag, srv.OwnedFlags)
	}
}
