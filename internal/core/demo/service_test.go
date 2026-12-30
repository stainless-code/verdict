package democore

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	fetchcore "github.com/stainless-code/verdict/internal/core/fetch"
	runcore "github.com/stainless-code/verdict/internal/core/run"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/testkit"
)

var errUnexpectedArgv = errors.New("unexpected argv")

type scriptCmd struct {
	t       *testing.T
	results map[string]core.Result
	look    func(string) (string, error)
	calls   [][]string
	pinned  []string
}

func (s *scriptCmd) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	s.t.Helper()
	if err := ctx.Err(); err != nil {
		return core.Result{}, err
	}
	argv := slices.Clone(cmd.Argv)
	if argv[0] == "git" {
		root, args, ok := gitcmd.Split(argv)
		if !ok || root != "." || cmd.Env == nil {
			s.t.Errorf("git call %q is not hook-free in the working directory", argv)
		}
		argv = slices.Concat([]string{"git"}, args)
	}
	s.calls = append(s.calls, argv)
	s.pinned = append(s.pinned, core.HostOf(ctx))
	res, ok := s.results[strings.Join(argv, "\x00")]
	if !ok {
		return core.Result{}, errUnexpectedArgv
	}
	return res, nil
}

func (s *scriptCmd) LookPath(tool string) error {
	if s.look == nil {
		return nil
	}
	if _, err := s.look(tool); err != nil {
		return &core.MissingToolError{Tool: tool}
	}
	return nil
}

func lookTool(installed ...string) func(string) (string, error) {
	return func(bin string) (string, error) {
		if slices.Contains(installed, bin) {
			return "/usr/local/bin/" + bin, nil
		}
		return "", fmt.Errorf("%s: not found", bin)
	}
}

func failResult(stderr string) core.Result {
	return core.Result{Stderr: stderr, ExitCode: 1}
}

type demoEnv struct {
	req     *Request
	cmdr    *scriptCmd
	agent   *scriptCmd
	collect *testkit.Collector
	tmp     string
}

func newDemoEnv(t *testing.T, target, agent string, installed ...string) *demoEnv {
	t.Helper()
	tmp := t.TempDir()
	cmdr := &scriptCmd{t: t, results: map[string]core.Result{}, look: lookTool(installed...)}
	c := &testkit.Collector{}
	root := tmp
	read := core.ReadRequest{
		Runtime: &core.Runtime{Env: map[string]string{}, Now: testkit.FixedNow, Progress: c},
		Root:    &root,
	}
	return &demoEnv{
		tmp:     tmp,
		cmdr:    cmdr,
		agent:   &scriptCmd{t: t, results: map[string]core.Result{}, look: lookTool(installed...)},
		collect: c,
		req: &Request{
			ReadRequest:    read,
			Target:         target,
			Agent:          agent,
			TmpRoot:        tmp,
			LookPath:       lookTool(installed...),
			Commander:      cmdr,
			AgentCommander: &scriptCmd{t: t, results: map[string]core.Result{}},
			Environ:        []string{"PATH=/usr/bin"},
		},
	}
}

func (e *demoEnv) tempDirs(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(e.tmp)
	if err != nil {
		t.Fatalf("read temp root: %v", err)
	}
	var out []string
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "verdict-demo-") {
			out = append(out, entry.Name())
		}
	}
	return out
}

func TestRunRefusesBadTargetBeforeAnyWork(t *testing.T) {
	t.Parallel()
	env := newDemoEnv(t, "https://gitlab.com/acme/app/pull/7", "", "claude")
	_, ref := Run(t.Context(), env.req)
	if ref == nil || ref.Code != codeBadTarget {
		t.Fatalf("ref = %v, want %s", ref, codeBadTarget)
	}
	if len(env.cmdr.calls) != 0 {
		t.Errorf("host calls = %q, want none", env.cmdr.calls)
	}
	if dirs := env.tempDirs(t); len(dirs) != 0 {
		t.Errorf("temp dirs = %q, want none", dirs)
	}
}

func TestRunRefusesWithoutAnyAgent(t *testing.T) {
	t.Parallel()
	env := newDemoEnv(t, "https://github.com/acme/app/pull/7", "")
	_, ref := Run(t.Context(), env.req)
	if ref == nil || ref.Code != codeAgentMissing {
		t.Fatalf("ref = %v, want %s", ref, codeAgentMissing)
	}
	if lines := strings.Split(ref.Message, "\n"); len(lines) != 2 {
		t.Errorf("message = %q, want two lines", ref.Message)
	}
	if dirs := env.tempDirs(t); len(dirs) != 0 {
		t.Errorf("temp dirs = %q, want none", dirs)
	}
}

func TestRunUsesGhWhenSignedIn(t *testing.T) {
	t.Parallel()
	env := newDemoEnv(t, "https://github.com/acme/app/pull/7", "claude", "claude", "gh")
	env.cmdr.results["gh\x00auth\x00status\x00--hostname\x00github.com\x00--active\x00--no-refresh"] = core.Result{}
	_, ref := Run(t.Context(), env.req)
	if ref == nil {
		t.Fatal("run succeeded against an unscripted fetch; the leg grades the probe order")
	}
	assertFirstCalls(t, env.cmdr.calls,
		[]string{"gh", "auth", "status", "--hostname", "github.com", "--active", "--no-refresh"},
		[]string{"gh", "pr", "view"})
	if slices.Contains(env.collect.Warnings, msgGhAnon) {
		t.Errorf("warnings = %q, want no anonymous-transport warning", env.collect.Warnings)
	}
}

func TestRunPinsHostCallsToGitHub(t *testing.T) {
	t.Parallel()
	env := newDemoEnv(t, "https://github.com/acme/app/pull/7", "claude", "claude", "gh")
	env.cmdr.results["gh\x00auth\x00status\x00--hostname\x00github.com\x00--active\x00--no-refresh"] = core.Result{}
	if _, ref := Run(t.Context(), env.req); ref == nil {
		t.Fatal("run succeeded against an unscripted fetch")
	}
	if len(env.cmdr.pinned) < 2 {
		t.Fatalf("calls = %q, want the login probe and the fetch", env.cmdr.calls)
	}
	for i, host := range env.cmdr.pinned {
		if host != "github.com" {
			t.Errorf("%q ran pinned to %q, want github.com", env.cmdr.calls[i], host)
		}
		if _, ref := core.PinHostArgv(env.cmdr.calls[i], host); ref != nil {
			t.Errorf("the runner would refuse %q: %v", env.cmdr.calls[i], ref)
		}
	}
}

func TestRunFallsBackToPublicAPI(t *testing.T) {
	t.Parallel()
	env := newDemoEnv(t, "https://github.com/acme/app/pull/7", "claude", "claude", "gh", "curl")
	env.cmdr.results["gh\x00auth\x00status\x00--hostname\x00github.com\x00--active\x00--no-refresh"] = failResult("not logged in")
	_, ref := Run(t.Context(), env.req)
	if ref == nil {
		t.Fatal("run succeeded against an unscripted fetch")
	}
	if !slices.Contains(env.collect.Warnings, msgGhAnon) {
		t.Fatalf("warnings = %q, want %q", env.collect.Warnings, msgGhAnon)
	}
	assertFirstCalls(t, env.cmdr.calls,
		[]string{"gh", "auth", "status", "--hostname", "github.com", "--active", "--no-refresh"},
		[]string{"curl", "--disable", "-sSfL", "https://api.github.com/repos/acme/app/pulls/7"})
}

func assertFirstCalls(t *testing.T, calls [][]string, want ...[]string) {
	t.Helper()
	if len(calls) < len(want) {
		t.Fatalf("calls = %q, want at least %d", calls, len(want))
	}
	for i, prefix := range want {
		if !slices.Equal(calls[i][:len(prefix)], prefix) {
			t.Errorf("call %d = %q, want prefix %q", i, calls[i], prefix)
		}
	}
}

func TestRunRemovesTempDirOnRefusal(t *testing.T) {
	t.Parallel()
	env := newDemoEnv(t, "https://github.com/acme/app/pull/7", "claude", "claude", "gh", "curl")
	env.cmdr.results["gh\x00auth\x00status\x00--hostname\x00github.com\x00--active\x00--no-refresh"] = failResult("not logged in")
	if _, ref := Run(t.Context(), env.req); ref == nil {
		t.Fatal("run succeeded against an unscripted fetch")
	}
	if dirs := env.tempDirs(t); len(dirs) != 0 {
		t.Errorf("temp dirs = %q, want none after a refusal", dirs)
	}
	kept := newDemoEnv(t, "https://github.com/acme/app/pull/7", "claude", "claude", "gh", "curl")
	kept.req.Keep = true
	kept.cmdr.results["gh\x00auth\x00status\x00--hostname\x00github.com\x00--active\x00--no-refresh"] = failResult("not logged in")
	if _, ref := Run(t.Context(), kept.req); ref == nil {
		t.Fatal("kept run succeeded against an unscripted fetch")
	}
	keptDirs := kept.tempDirs(t)
	if len(keptDirs) != 1 {
		t.Fatalf("temp dirs = %q, want exactly one kept", keptDirs)
	}
	physical, err := filepath.EvalSymlinks(kept.tmp)
	if err != nil {
		t.Fatalf("resolve the test temp root: %v", err)
	}
	assertWarningNamed(t, kept.req.Progress, keptMessage+filepath.Join(physical, keptDirs[0]))
}

func assertWarningNamed(t *testing.T, progress core.Progress, want string) {
	t.Helper()
	collector, ok := progress.(*testkit.Collector)
	if !ok {
		t.Fatalf("progress = %T, want the test collector", progress)
	}
	if !slices.Contains(collector.Warnings, want) {
		t.Errorf("warnings = %q, want %q", collector.Warnings, want)
	}
}

func TestRunLocalNeedsACheckout(t *testing.T) {
	t.Parallel()
	env := newDemoEnv(t, "", "", "claude")
	_, ref := Run(t.Context(), env.req)
	if ref == nil || ref.Code != codeNotARepo {
		t.Fatalf("ref = %v, want %s", ref, codeNotARepo)
	}
	for _, want := range []string{"public pull request URL", "inside a git repository"} {
		if !strings.Contains(ref.Message, want) {
			t.Errorf("message = %q, want it to name %q", ref.Message, want)
		}
	}
	if dirs := env.tempDirs(t); len(dirs) != 0 {
		t.Errorf("temp dirs = %q, want none", dirs)
	}
}

func TestLocalModeSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		wantCode string
		results  map[string]core.Result
		want     fetchcore.LocalFlags

		wantNoCommit bool
	}{
		{
			name:    "dirty tree reads the worktree",
			results: map[string]core.Result{"git\x00-c\x00diff.autoRefreshIndex=false\x00diff\x00--quiet\x00HEAD": {ExitCode: 1}},
			want:    fetchcore.LocalFlags{},
		},
		{
			name: "clean tree reads the last commit",
			results: map[string]core.Result{
				"git\x00-c\x00diff.autoRefreshIndex=false\x00diff\x00--quiet\x00HEAD": {},
				"git\x00rev-parse\x00--verify\x00HEAD~1^{commit}":                     {},
			},
			want: fetchcore.LocalFlags{RangeSpec: parentsRange},
		},
		{
			name: "clean root commit has nothing to review",
			results: map[string]core.Result{
				"git\x00-c\x00diff.autoRefreshIndex=false\x00diff\x00--quiet\x00HEAD": {},
				"git\x00rev-parse\x00--verify\x00HEAD~1^{commit}":                     {ExitCode: 1},
			},
			wantCode: codeBadRange,
		},
		{
			name: "no commit yet",
			results: map[string]core.Result{
				"git\x00-c\x00diff.autoRefreshIndex=false\x00diff\x00--quiet\x00HEAD": {ExitCode: 128},
				"git\x00rev-parse\x00--verify\x00-q\x00HEAD":                          {ExitCode: 1},
			},
			wantCode: codeFetchFailed, wantNoCommit: true,
		},
		{
			name: "a git that fails is not a missing commit",
			results: map[string]core.Result{
				"git\x00-c\x00diff.autoRefreshIndex=false\x00diff\x00--quiet\x00HEAD": {ExitCode: 128},
				"git\x00rev-parse\x00--verify\x00-q\x00HEAD":                          {ExitCode: 128},
			},
			wantCode: codeFetchFailed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertLocalMode(t, tc.results, tc.want.RangeSpec, tc.wantCode, tc.wantNoCommit)
		})
	}
}

func assertLocalMode(t *testing.T, results map[string]core.Result, wantRange, wantCode string, wantNoCommit bool) {
	t.Helper()
	env := newDemoEnv(t, "", "claude", "claude")
	env.req.Checkout = t.TempDir()
	env.cmdr.results = results
	flags, ref := localMode(t.Context(), env.req)
	if wantCode != "" {
		if ref == nil || ref.Code != wantCode || ref.NoCommit != wantNoCommit {
			t.Fatalf("ref = %+v, want %s, no commit %v", ref, wantCode, wantNoCommit)
		}
		return
	}
	if ref != nil {
		t.Fatalf("localMode refused: %v", ref)
	}
	if flags.RangeSpec != wantRange {
		t.Errorf("RangeSpec = %q, want %q", flags.RangeSpec, wantRange)
	}
}

const untrackedArgv = "git\x00ls-files\x00--others\x00--exclude-standard\x00--full-name\x00:/"

// Nobody stages what verdict itself keeps.
func TestLocalModeNeverCountsVerdictsOwnFiles(t *testing.T) {
	t.Parallel()
	env := newDemoEnv(t, "", "claude", "claude")
	env.req.Checkout = t.TempDir()
	env.cmdr.results = map[string]core.Result{untrackedArgv: {Stdout: ".verdict/.gitignore\n.verdict/config.json\n"}}
	if hasUntracked(t.Context(), env.req) {
		t.Error("verdict's own files count as untracked work")
	}
}

func TestLocalModeWarnsAboutUntrackedFiles(t *testing.T) {
	t.Parallel()
	clean := map[string]core.Result{
		"git\x00-c\x00diff.autoRefreshIndex=false\x00diff\x00--quiet\x00HEAD": {},
		"git\x00rev-parse\x00--verify\x00HEAD~1^{commit}":                     {},
		untrackedArgv: {Stdout: "draft.md\n"},
	}
	env := newDemoEnv(t, "", "claude", "claude")
	env.req.Checkout = t.TempDir()
	env.cmdr.results = clean
	if _, ref := localMode(t.Context(), env.req); ref != nil {
		t.Fatalf("localMode refused: %v", ref)
	}
	assertWarningNamed(t, env.req.Progress, msgUntrackedExcluded)

	quiet := newDemoEnv(t, "", "claude", "claude")
	quiet.req.Checkout = t.TempDir()
	quiet.cmdr.results = map[string]core.Result{
		"git\x00-c\x00diff.autoRefreshIndex=false\x00diff\x00--quiet\x00HEAD":    {},
		"git\x00rev-parse\x00--verify\x00HEAD~1^{commit}":                        {},
		"git\x00ls-files\x00--others\x00--exclude-standard\x00--full-name\x00:/": {},
	}
	if _, ref := localMode(t.Context(), quiet.req); ref != nil {
		t.Fatalf("localMode refused: %v", ref)
	}
	if collector, ok := quiet.req.Progress.(*testkit.Collector); ok && slices.Contains(collector.Warnings, msgUntrackedExcluded) {
		t.Errorf("warnings = %q, want no untracked note for a clean listing", collector.Warnings)
	}
}

func TestStageWarningsKeepsAnEarlierLineOnce(t *testing.T) {
	t.Parallel()
	fetch := []string{"read anonymously", "controls absent"}
	ran := stageWarnings(fetch, []string{"read anonymously", "controls absent", "agent wrote late"})
	if got, want := strings.Join(ran, "|"), "read anonymously|controls absent|agent wrote late"; got != want {
		t.Errorf("stageWarnings = %q, want %q", got, want)
	}
	recorded := stageWarnings(ran, []string{"read anonymously", "agent wrote late", "receipt stored"})
	if got, want := strings.Join(recorded, "|"),
		"read anonymously|controls absent|agent wrote late|receipt stored"; got != want {
		t.Errorf("second stageWarnings = %q, want %q", got, want)
	}
}

func TestTempRootRefusesAParentInsideTheCheckout(t *testing.T) {
	t.Parallel()
	checkout := t.TempDir()
	inCheckout := filepath.Join(checkout, "tmp")
	if err := os.MkdirAll(inCheckout, 0o700); err != nil {
		t.Fatalf("create the in-checkout temp parent: %v", err)
	}
	for _, parent := range []string{inCheckout, checkout} {
		assertTempParentRefused(t, checkout, parent)
	}
	if entries, err := os.ReadDir(inCheckout); err != nil || len(entries) != 0 {
		t.Errorf("temp parent = %q (err %v), want nothing created", entries, err)
	}
	assertTempParentAccepted(t, checkout, t.TempDir())
}

func TestTempRootRefusesInsideTheCallerRoot(t *testing.T) {
	t.Parallel()
	caller := t.TempDir()
	env := newDemoEnv(t, "https://github.com/acme/app/pull/7", "claude", "claude")
	env.req.CallerRoot = caller
	env.req.TmpRoot = filepath.Join(caller, "tmp")
	if err := os.MkdirAll(env.req.TmpRoot, 0o700); err != nil {
		t.Fatalf("create the in-checkout temp parent: %v", err)
	}
	_, ref := tempRoot(env.req)
	if ref == nil || ref.Code != codeFetchFailed {
		t.Fatalf("ref = %v, want %s", ref, codeFetchFailed)
	}
	if strings.Contains(ref.Message, "public PR URL") {
		t.Errorf("message = %q, want no URL escape hatch", ref.Message)
	}
	if !strings.Contains(ref.Message, "inside the checkout") {
		t.Errorf("message = %q, want it to name the checkout", ref.Message)
	}
	env.req.CallerRoot = t.TempDir()
	if dir, ref := tempRoot(env.req); ref != nil {
		t.Fatalf("a parent outside the caller root refused: %v", ref)
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
	}
}

func TestTempDirRefusalRemovesADirectoryInsideTheCheckout(t *testing.T) {
	t.Parallel()
	env := newDemoEnv(t, "https://github.com/acme/app/pull/7", "claude", "claude")
	checkout := t.TempDir()
	dir := filepath.Join(checkout, "verdict-demo-planted")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("create the planted bundle: %v", err)
	}
	ref := tempDirRefusal(env.req, dir, checkout)
	if ref == nil || ref.Code != codeFetchFailed {
		t.Fatalf("ref = %v, want %s", ref, codeFetchFailed)
	}
	if !strings.Contains(ref.Message, "resolved inside the checkout") {
		t.Errorf("message = %q, want the post-resolution refusal", ref.Message)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the directory inside the checkout survived: %v", err)
	}
	outside := t.TempDir()
	if ref := tempDirRefusal(env.req, outside, checkout); ref != nil {
		t.Fatalf("ref = %v, want nil for a directory outside the checkout", ref)
	}
	if _, err := os.Lstat(outside); err != nil {
		t.Errorf("a directory outside the checkout was touched: %v", err)
	}
}

func assertTempParentRefused(t *testing.T, checkout, parent string) {
	t.Helper()
	env := newDemoEnv(t, "", "claude", "claude")
	env.req.Checkout = checkout
	env.req.TmpRoot = parent
	dir, ref := tempRoot(env.req)
	if ref == nil || ref.Code != codeFetchFailed {
		t.Fatalf("tempRoot(%s) ref = %v, want %s", parent, ref, codeFetchFailed)
	}
	if dir != "" {
		t.Errorf("dir = %q, want empty alongside the refusal", dir)
	}
	for _, want := range []string{mustResolve(t, checkout), "inside the checkout", "TMPDIR"} {
		if !strings.Contains(ref.Message, want) {
			t.Errorf("message = %q, want it to name %q", ref.Message, want)
		}
	}
}

func assertTempParentAccepted(t *testing.T, checkout, parent string) {
	t.Helper()
	env := newDemoEnv(t, "", "claude", "claude")
	env.req.Checkout = checkout
	env.req.TmpRoot = parent
	dir, ref := tempRoot(env.req)
	if ref != nil {
		t.Fatalf("sibling parent refused: %v", ref)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if root := mustResolve(t, parent); !strings.HasPrefix(dir, root) {
		t.Errorf("dir = %q, want it under %q", dir, root)
	}
}

func mustResolve(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolve %s: %v", path, err)
	}
	return resolved
}

func TestInside(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		dir, path string
		want      bool
	}{
		{"/repo", "/repo", true},
		{"/repo/tmp", "/repo", true},
		{"/repo-2", "/repo", false},
		{"/other", "/repo", false},
		{"/repo/tmp", "/repo/", true},
	} {
		dir, path := filepath.FromSlash(tc.dir), filepath.FromSlash(tc.path)
		if got := inside(dir, path); got != tc.want {
			t.Errorf("inside(%q, %q) = %v, want %v", dir, path, got, tc.want)
		}
	}
}

func TestRemoveTempWarnsOnCleanupFailure(t *testing.T) {
	t.Parallel()
	env := newDemoEnv(t, "", "claude", "claude")
	env.req.RemoveAll = func(string) error { return errors.New("device busy") }
	dir := "/tmp/verdict-demo-stubborn"
	resp := &Response{}
	removeTemp(env.req, dir, resp)
	want := "could not remove " + dir + ": device busy"
	if len(resp.Warnings) != 1 || resp.Warnings[0] != want {
		t.Fatalf("warnings = %q, want exactly %q", resp.Warnings, want)
	}
	assertWarningNamed(t, env.req.Progress, want)
}

func TestRemoveTempSuccessIsSilent(t *testing.T) {
	t.Parallel()
	env := newDemoEnv(t, "", "claude", "claude")
	removed := ""
	env.req.RemoveAll = func(dir string) error {
		removed = dir
		return nil
	}
	resp := &Response{}
	removeTemp(env.req, "/tmp/verdict-demo-gone", resp)
	if removed != "/tmp/verdict-demo-gone" {
		t.Errorf("removed = %q, want the bundle directory", removed)
	}
	if len(resp.Warnings) != 0 {
		t.Errorf("warnings = %q, want none", resp.Warnings)
	}
}

func TestLocalModeCanceledProbes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		probe func(context.Context, *Request) *core.RefusalError
		name  string
	}{
		{name: "dirty probe", probe: func(ctx context.Context, req *Request) *core.RefusalError {
			_, ref := gitDirty(ctx, req)
			return ref
		}},
		{name: "parent probe", probe: func(ctx context.Context, req *Request) *core.RefusalError {
			_, ref := hasParentCommit(ctx, req)
			return ref
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := newDemoEnv(t, "", "claude", "claude")
			env.req.Checkout = t.TempDir()
			env.req.Commander = &spawnedCmd{}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			ref := tc.probe(ctx, env.req)
			if ref == nil || ref.Code != "canceled" {
				t.Fatalf("ref = %v, want canceled", ref)
			}
		})
	}
}

func TestGitDirtyDoesNotRefresh(t *testing.T) {
	t.Parallel()
	env := newDemoEnv(t, "", "claude", "claude")
	env.req.Checkout = t.TempDir()
	env.cmdr.results["git\x00-c\x00diff.autoRefreshIndex=false\x00diff\x00--quiet\x00HEAD"] = core.Result{ExitCode: 1}
	dirty, ref := gitDirty(t.Context(), env.req)
	if ref != nil {
		t.Fatalf("gitDirty refused: %v", ref)
	}
	if !dirty {
		t.Error("dirty = false, want true for exit 1")
	}
	if len(env.cmdr.calls) != 1 {
		t.Fatalf("calls = %q, want one", env.cmdr.calls)
	}
	want := "git -c diff.autoRefreshIndex=false diff --quiet HEAD"
	if got := strings.Join(env.cmdr.calls[0], " "); got != want {
		t.Errorf("argv = %q, want %q", got, want)
	}
}

func TestGhSignedInWalksTheFlagLadder(t *testing.T) {
	t.Parallel()
	for _, tc := range ghLadderCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertGhLadder(t, tc)
		})
	}
	assertGhProbe(t, core.Result{}, true)
	assertGhProbe(t, failResult("not logged in"), false)
}

type ghLadderCase struct {
	unknown map[string]bool
	name    string
	want    bool
	calls   int
}

func ghLadderCases() []ghLadderCase {
	return []ghLadderCase{
		{name: "modern gh answers at once", want: true, calls: 1},
		{name: "gh without --no-refresh", unknown: map[string]bool{"--no-refresh": true}, want: true, calls: 2},
		{name: "gh without --active", unknown: map[string]bool{"--active": true}, want: true, calls: 3},
		{
			name:    "gh without either flag",
			unknown: map[string]bool{"--no-refresh": true, "--active": true},
			want:    true, calls: 4,
		},
	}
}

func assertGhLadder(t *testing.T, tc ghLadderCase) {
	t.Helper()
	env := newDemoEnv(t, "", "claude", "gh")
	for _, rung := range ghAuthLadder {
		key := "gh\x00" + strings.Join(rung, "\x00")
		env.cmdr.results[key] = rungAnswer(rung, tc.unknown)
	}
	if got := ghSignedIn(t.Context(), env.req); got != tc.want {
		t.Errorf("ghSignedIn = %v, want %v", got, tc.want)
	}
	if len(env.cmdr.calls) != tc.calls {
		t.Fatalf("calls = %q, want %d", env.cmdr.calls, tc.calls)
	}
}

func rungAnswer(rung []string, unknown map[string]bool) core.Result {
	for _, arg := range rung {
		if unknown[arg] {
			return failResult("unknown flag: " + arg)
		}
	}
	return core.Result{}
}

func assertGhProbe(t *testing.T, first core.Result, want bool) {
	t.Helper()
	env := newDemoEnv(t, "", "claude", "gh")
	env.cmdr.results["gh\x00auth\x00status\x00--hostname\x00github.com\x00--active\x00--no-refresh"] = first
	if got := ghSignedIn(t.Context(), env.req); got != want {
		t.Errorf("ghSignedIn = %v, want %v", got, want)
	}
	if len(env.cmdr.calls) != 1 {
		t.Errorf("calls = %q, want exactly one probe", env.cmdr.calls)
	}
	if got := strings.Join(env.cmdr.calls[0], " "); got != "gh auth status --hostname github.com --active --no-refresh" {
		t.Errorf("argv = %q, want the active-account probe first", got)
	}
}

type spawnedCmd struct{}

func (spawnedCmd) Run(context.Context, *core.Command) (core.Result, error) {
	return core.Result{}, nil
}

func (spawnedCmd) LookPath(string) error { return nil }

func TestResolveTempDirRemovesAnUnresolvableDir(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	loop := filepath.Join(root, "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	dir, ref := resolveTempDir(loop)
	if ref == nil || ref.Code != codeFetchFailed {
		t.Fatalf("ref = %v, want %s", ref, codeFetchFailed)
	}
	if dir != "" {
		t.Errorf("dir = %q, want empty alongside the refusal", dir)
	}
	if _, err := os.Lstat(loop); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the unresolvable directory survived: %v", err)
	}
}

func TestOriginSlug(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		url  string
		want string
	}{
		{"https", "https://github.com/acme/app.git\n", "acme/app"},
		{"https without suffix", "https://github.com/acme/app", "acme/app"},
		{"ssh scp form", "git@github.com:acme/app.git\n", "acme/app"},
		{"ssh url", "ssh://git@github.com/acme/app.git\n", "acme/app"},
		{"deeper path refuses", "https://github.com/acme/app/tree/main", "local/repo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := newDemoEnv(t, "", "claude", "claude")
			env.req.Checkout = filepath.Join(t.TempDir(), "repo")
			env.cmdr.results["git\x00remote\x00get-url\x00origin"] = core.Result{Stdout: tc.url}
			if got := originSlug(t.Context(), env.req); got != tc.want {
				t.Errorf("originSlug = %q, want %q", got, tc.want)
			}
		})
	}
	env := newDemoEnv(t, "", "claude", "claude")
	env.req.Checkout = filepath.Join(t.TempDir(), "repo")
	if got := originSlug(t.Context(), env.req); got != "local/repo" {
		t.Errorf("originSlug without origin = %q, want local/repo", got)
	}
}

func TestRunCanceled(t *testing.T) {
	t.Parallel()
	env := newDemoEnv(t, "https://github.com/acme/app/pull/7", "claude", "claude")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, ref := Run(ctx, env.req)
	if ref == nil || ref.Code != "canceled" {
		t.Fatalf("ref = %v, want canceled", ref)
	}
	if len(env.cmdr.calls) != 0 {
		t.Errorf("host calls = %q, want none", env.cmdr.calls)
	}
}

func TestDataWireShape(t *testing.T) {
	t.Parallel()
	wire, ok := core.Wire(&Data{}).(*jq.Obj)
	if !ok {
		t.Fatalf("core.Wire(Data) = %T, want a wire object", core.Wire(&Data{}))
	}
	want := []string{
		"mode", "fetched_via", "head_sha", "base_sha", "agent", "finders",
		"review_body", "topology", "findings", "approval", "bundle_dir", "kept", "duration_ms",
	}
	if got := strings.Join(wire.Keys, " "); got != strings.Join(want, " ") {
		t.Errorf("data keys = %v, want %v", wire.Keys, want)
	}
}

func TestWatchdogBudget(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ raw, want string }{
		{raw: "", want: runcore.DefaultTimeoutS},
		{raw: "900", want: "900"},
		{raw: "abc", want: "abc"},
	} {
		if got := watchdogBudget(tc.raw); got != tc.want {
			t.Fatalf("watchdogBudget(%q) = %q; want %q", tc.raw, got, tc.want)
		}
	}
}

func (*scriptCmd) SimulatesProcesses() bool { return true }
