package run

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

type probeCdr struct {
	answer  func(argv []string) (core.Result, error)
	onWrite func()
	calls   []*core.Command
}

func (p *probeCdr) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	p.calls = append(p.calls, cmd)
	if p.answer != nil {
		return p.answer(cmd.Argv)
	}
	if p.onWrite != nil {
		p.onWrite()
	}
	return core.Result{}, nil
}

func probeDef() config.PersonalAgent {
	return config.PersonalAgent{
		Name: "local", Binary: "local-agent", Args: []string{"exec"},
		PromptFlag: "-p", Install: "brew install local-agent",
		ProbeArgs: []string{"ask", "--help"}, ProbeMatch: "ask",
	}
}

func probeRequest(root string, cdr *probeCdr) *core.RunRequest {
	req := request(root, cdr)
	req.Agent = "local"
	req.LookPath = func(string) (string, error) { return "/opt/agents/local-agent", nil }
	optIn(req)
	return req
}

func (p *probeCdr) launches() int {
	n := 0
	for _, cmd := range p.calls {
		if len(cmd.Argv) > 1 && cmd.Argv[1] == "exec" {
			n++
		}
	}
	return n
}

func TestProbeMatchingLaunches(t *testing.T) {
	t.Parallel()
	root, dir, cdr := probeFixture(t)
	_, ref := WithAgents(t.Context(), probeRequest(root, cdr), []config.PersonalAgent{probeDef()})
	if ref != nil {
		t.Fatalf("launch refused: %v", ref)
	}
	if len(cdr.calls) != 2 || cdr.launches() != 1 {
		t.Fatalf("commands = %d, launches = %d; want a probe and one launch", len(cdr.calls), cdr.launches())
	}
	assertProbeCommand(t, root, cdr.calls[0])
	assertProbeRecord(t, dir)
}

func probeFixture(t *testing.T) (string, string, *probeCdr) {
	t.Helper()
	root := fixtureRoot(t)
	dir := bundleDir(root)
	cdr := &probeCdr{answer: func(argv []string) (core.Result, error) {
		if slices.Equal(argv[1:], []string{"ask", "--help"}) {
			return core.Result{Stdout: "Usage: local-agent ask --help\n"}, nil
		}
		if slices.Contains(argv, "exec") {
			writeReview(t, dir)
		}
		return core.Result{}, nil
	}}
	return root, dir, cdr
}

func assertProbeCommand(t *testing.T, root string, cmd *core.Command) {
	t.Helper()
	if want := []string{resolvedFixture(t, "/opt/agents/local-agent"), "ask", "--help"}; !slices.Equal(cmd.Argv, want) {
		t.Errorf("probe argv = %q, want %q", cmd.Argv, want)
	}
	if cmd.OutputCap != 1024*1024 {
		t.Errorf("probe capture cap = %d, want 1048576", cmd.OutputCap)
	}
	assertProbeDir(t, root, cmd)
	if cmd.Stdin == nil {
		t.Fatal("probe inherited stdin; want no stdin")
	}
	buf := make([]byte, 1)
	if n, err := cmd.Stdin.Read(buf); n != 0 || err != io.EOF {
		t.Errorf("probe stdin read = %d, %v; want EOF", n, err)
	}
}

func assertProbeDir(t *testing.T, root string, cmd *core.Command) {
	t.Helper()
	if cmd.Dir == root || !strings.HasPrefix(filepath.Base(cmd.Dir), "verdict-probe-") {
		t.Errorf("probe dir = %q; want a directory of its own, not %q", cmd.Dir, root)
	}
	if _, err := os.Lstat(cmd.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("probe dir %q survived the probe: %v", cmd.Dir, err)
	}
	want := []string{
		"ANTHROPIC_API_KEY=sk-ant-0123456789abcdef", "PWD=" + cmd.Dir, "TMPDIR=" + cmd.Dir, "TMP=" + cmd.Dir,
		"TEMP=" + cmd.Dir,
	}
	if !slices.Equal(cmd.Env, want) {
		t.Errorf("probe env = %q, want %q", cmd.Env, want)
	}
}

func probeHomeOf(root string) string {
	return filepath.Join(fixtureEnv(root)["XDG_CACHE_HOME"], "verdict", "probe")
}

func TestProbeRunsInYourOwnDirectory(t *testing.T) {
	t.Parallel()
	root, _, cdr := probeFixture(t)
	home := probeHomeOf(root)
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, ref := WithAgents(t.Context(), probeRequest(root, cdr), []config.PersonalAgent{probeDef()}); ref != nil {
		t.Fatalf("launch refused: %v", ref)
	}
	if got, want := filepath.Dir(cdr.calls[0].Dir), contenttree.Resolved(home); got != want {
		t.Errorf("the probe ran in %s, want a directory of %s", cdr.calls[0].Dir, want)
	}
	info, err := os.Lstat(home)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); runtime.GOOS != goosWindows && perm != 0o700 {
		t.Errorf("the probe directory is %o, want 700", perm)
	}
}

func TestProbeWithoutADirectoryOfYourOwnRunsNothing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, root string, env map[string]string)
		want    string
	}{
		"none set": {want: "no cache directory", prepare: func(_ *testing.T, _ string, env map[string]string) {
			delete(env, "XDG_CACHE_HOME")
		}},
		"inside the checkout": {want: "is inside the checkout", prepare: func(_ *testing.T, root string, env map[string]string) {
			env["XDG_CACHE_HOME"] = filepath.Join(root, "cache")
		}},
		"a file": {want: "is a link or not a directory", prepare: func(t *testing.T, root string, _ map[string]string) {
			t.Helper()
			writeUnder(t, filepath.Dir(probeHomeOf(root)), "probe", "")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, _, cdr := probeFixture(t)
			req := probeRequest(root, cdr)
			tc.prepare(t, root, req.Env)
			assertUnprobed(t, req, cdr, tc.want)
		})
	}
}

func assertUnprobed(t *testing.T, req *core.RunRequest, cdr *probeCdr, want string) {
	t.Helper()
	_, ref := WithAgents(t.Context(), req, []config.PersonalAgent{probeDef()})
	if ref == nil || ref.Code != codeAgentMismatch || !strings.Contains(ref.Message, want) {
		t.Errorf("refusal = %+v, want %s saying %q", ref, codeAgentMismatch, want)
	}
	if len(cdr.calls) != 0 {
		t.Errorf("ran %d processes, want none", len(cdr.calls))
	}
}

func assertProbeRecord(t *testing.T, dir string) {
	t.Helper()
	rec := readLauncher(t, dir)
	got, isMap := jq.AsMap(rec["probe"])
	if !isMap || got["ok"] != true {
		t.Fatalf("launcher probe = %v, want ok=true", rec["probe"])
	}
	if args, ok := got["args"].([]any); !ok || !slices.Equal(args, []any{"ask", "--help"}) {
		t.Errorf("launcher probe args = %v, want [ask --help]", got["args"])
	}
}

type probeRefusalCase struct {
	name   string
	answer func(argv []string) (core.Result, error)
	want   string
}

func TestProbeRefusalsBeforeLaunch(t *testing.T) {
	t.Parallel()
	tests := []probeRefusalCase{
		{
			name: "non-zero exit",
			answer: func([]string) (core.Result, error) {
				return core.Result{ExitCode: 3, Stderr: "other tool"}, nil
			},
			want: "exited 3",
		},
		{
			name: "timeout",
			answer: func([]string) (core.Result, error) {
				return core.Result{TimedOut: true}, nil
			},
			want: "timed out",
		},
		{
			name: "left processes behind",
			answer: func([]string) (core.Result, error) {
				return core.Result{TimedOut: true, Decoy: true, Stdout: "a different agent"}, nil
			},
			want: "did not contain",
		},
		{
			name: "missing match",
			answer: func([]string) (core.Result, error) {
				return core.Result{Stdout: "a different agent"}, nil
			},
			want: "did not contain",
		},
		{
			name: "spawn error",
			answer: func([]string) (core.Result, error) {
				return core.Result{}, errors.New("permission denied")
			},
			want: "could not run",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { assertProbeRefusal(t, tc) })
	}
}

func assertProbeRefusal(t *testing.T, tc probeRefusalCase) {
	t.Helper()
	root := fixtureRoot(t)
	cdr := &probeCdr{answer: tc.answer}
	_, ref := WithAgents(t.Context(), probeRequest(root, cdr), []config.PersonalAgent{probeDef()})
	if ref == nil || ref.Code != "agent-mismatch" {
		t.Fatalf("refusal = %+v, want agent-mismatch", ref)
	}
	if cdr.launches() != 0 {
		t.Errorf("launches = %d, want zero", cdr.launches())
	}
	assertProbeMessage(t, ref.Message, tc.want)
}

func assertProbeMessage(t *testing.T, message, result string) {
	t.Helper()
	for _, frag := range []string{"local", resolvedFixture(t, "/opt/agents/local-agent"), result} {
		if !strings.Contains(message, frag) {
			t.Errorf("message = %q, want it to name %q", message, frag)
		}
	}
	hint := core.HintFor("agent-mismatch")
	if !strings.Contains(hint, "settings.json") || !strings.Contains(hint, "--agent") {
		t.Errorf("hint = %q, want the settings.json and --agent remedy", hint)
	}
}

func TestProbeKeepsParentCancellation(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cdr := &probeCdr{answer: func([]string) (core.Result, error) {
		cancel()
		return core.Result{Stdout: "a different agent"}, nil
	}}
	_, ref := WithAgents(ctx, probeRequest(root, cdr), []config.PersonalAgent{probeDef()})
	if ref == nil || ref.Code != "canceled" {
		t.Fatalf("ref = %+v, want canceled", ref)
	}
	if ref.Message != msgCanceled {
		t.Errorf("message = %q, want %q", ref.Message, msgCanceled)
	}
	if cdr.launches() != 0 {
		t.Errorf("launches = %d, want zero", cdr.launches())
	}
}

func TestProbeSkippedUnderPrint(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	cdr := &probeCdr{answer: func([]string) (core.Result, error) {
		t.Fatal("a --print render spawned a process")
		return core.Result{}, nil
	}}
	req := probeRequest(root, cdr)
	req.Print = true
	resp, ref := WithAgents(t.Context(), req, []config.PersonalAgent{probeDef()})
	if ref != nil {
		t.Fatalf("print refused: %v", ref)
	}
	if len(cdr.calls) != 0 || !resp.Data.Printed {
		t.Errorf("calls = %d, printed = %v; want a render with no process", len(cdr.calls), resp.Data.Printed)
	}
}

type failingProbe struct{ launched atomic.Int32 }

func (f *failingProbe) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	if slices.Contains(cmd.Argv, "exec") {
		f.launched.Add(1)
	}
	return core.Result{ExitCode: 3, Stderr: "other tool"}, nil
}

func TestProbeRefusesBothFindersAsAgentMismatch(t *testing.T) {
	root := fixtureRoot(t)
	dir := bundleDir(root)
	writeCapture(t, dir, `{"schema_version":"1"}`)
	writeUnder(t, dir, "PR.json", `{"headRefOid":"head"}`)
	writeUnder(t, dir, "procedure.md", "authoritative procedure")
	cdr := &failingProbe{}
	req := request(root, cdr)
	req.Agent = "local"
	req.LookPath = func(string) (string, error) { return "/opt/agents/local-agent", nil }
	req.FindersRaw = "2"
	optIn(req)
	_, ref := WithAgents(t.Context(), req, []config.PersonalAgent{probeDef()})
	if ref == nil || ref.Code != "agent-mismatch" {
		t.Fatalf("refusal = %+v, want agent-mismatch", ref)
	}
	if n := cdr.launched.Load(); n != 0 {
		t.Errorf("launches = %d, want zero", n)
	}
}

func (*probeCdr) SimulatesProcesses() bool { return true }

func (*failingProbe) SimulatesProcesses() bool { return true }
