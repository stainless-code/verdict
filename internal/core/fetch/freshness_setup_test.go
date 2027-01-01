package fetchcore

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/reviewstate"
)

// setup is a checkout in which git commits other bytes than the disk holds, or
// overlooks an edit.
type setup struct {
	prepare func(t *testing.T, in checkout)
	edit    func(t *testing.T, in checkout)
	name    string
	unix    bool
	alone   bool // it sets variables of the whole process
}

var setups = []setup{
	{name: "plain", edit: editApp("reviewed\n")},
	{
		name: "line endings", edit: editApp("reviewed\r\nin two lines\r\n"),
		prepare: func(t *testing.T, in checkout) {
			t.Helper()
			in.write(t, ".gitattributes", "*.txt text\n")
		},
	},
	{
		name: "a filter such as git-lfs", edit: editApp("reviewed\n"),
		prepare: func(t *testing.T, in checkout) {
			t.Helper()
			in.write(t, ".gitattributes", "*.big filter=pointer\n")
			in.write(t, "untouched.big", "heavy\n")
			in.steps(t, []string{"config", "filter.pointer.clean", "tr a-z A-Z"}, []string{"config", "filter.pointer.required", "true"})
		},
	},
	{
		name: "an executable git takes for none", unix: true, edit: editApp("reviewed\n"),
		prepare: func(t *testing.T, in checkout) {
			t.Helper()
			in.steps(t, []string{"config", "core.fileMode", "false"})
			in.write(t, "tool.sh", "true\n")
			if err := os.Chmod(in.at("tool.sh"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	},
	{
		name: "line endings set in the environment", alone: true, edit: editApp("reviewed\r\nin two lines\r\n"),
		prepare: func(t *testing.T, _ checkout) {
			t.Helper()
			t.Setenv("GIT_CONFIG_COUNT", "1")
			t.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
			t.Setenv("GIT_CONFIG_VALUE_0", "input")
		},
	},
	{name: "an edit under assume-unchanged", edit: editHidden("--assume-unchanged")},
	{name: "an edit under skip-worktree", edit: editHidden("--skip-worktree")},
}

func editApp(content string) func(*testing.T, checkout) {
	return func(t *testing.T, in checkout) {
		t.Helper()
		in.write(t, "app.txt", content)
	}
}

func editHidden(bit string) func(*testing.T, checkout) {
	return func(t *testing.T, in checkout) {
		t.Helper()
		in.write(t, "app.txt", contentReviewed)
		in.steps(t, []string{"update-index", bit, "local.cfg"})
		in.write(t, "local.cfg", "my own setting\n")
	}
}

func TestStagingAndCommittingWhatWasReadKeepsTheReview(t *testing.T) {
	for _, at := range setups {
		if at.unix && runtime.GOOS == "windows" {
			continue
		}
		t.Run(at.name+"/worktree", func(t *testing.T) { at.keepsThroughTheDay(t, false) })
		t.Run(at.name+"/scan", func(t *testing.T) { at.keepsThroughTheDay(t, true) })
	}
}

func (at *setup) keepsThroughTheDay(t *testing.T, scan bool) {
	t.Helper()
	if !at.alone {
		t.Parallel()
	}
	in, app := newCheckout(t)
	in.write(t, app, contentBase)
	in.write(t, "local.cfg", "the shared setting\n")
	flags := &LocalFlags{}
	if scan {
		flags.Scan = []string{in.at(app)}
	}
	if at.prepare != nil {
		at.prepare(t, in)
	}
	in.steps(t, []string{"add", "-A"}, []string{"commit", "-qm", "one"})
	at.edit(t, in)
	bundle, err := in.fetchLocal(t, flags)
	if err != nil {
		t.Fatal(err)
	}
	// run asks through a commander that merges what git warns about into stdout.
	if ref := in.gateOf(t, bundle, coreexec.Watchdog{}); ref != nil {
		t.Errorf("right after the fetch: %s", ref.Message)
	}
	in.steps(t, []string{"add", "-A"})
	in.requireCounts(t, bundle, "staged")
	in.steps(t, []string{"commit", "-qm", "reviewed"})
	in.requireCounts(t, bundle, "committed")
	in.write(t, app, contentOther)
	if ref := in.gateOf(t, bundle, coreexec.Runner{}); ref == nil {
		t.Error("an edit afterwards still counts")
	}
}

func (in checkout) requireCounts(t *testing.T, bundle, when string) {
	t.Helper()
	if ref := in.gateOf(t, bundle, coreexec.Runner{}); ref != nil {
		t.Errorf("%s: %s", when, ref.Message)
	}
}

func (in checkout) gateOf(t *testing.T, bundle string, runner core.Commander) *core.RefusalError {
	t.Helper()
	return readcommon.CheckLocalGate(t.Context(), runner, in.dir, bundle)
}

// `ignore = all` hides a submodule's new commit from git diff, and the tree
// that a working tree is named by holds the commit of the index. A reviewer has
// to see the new one all the same, staged or not.
func TestSubmoduleCommitIsShown(t *testing.T) {
	for name, tc := range map[string]struct {
		stage []string
		flags LocalFlags
	}{
		"staged":              {stage: []string{"add", "-f", "sub"}, flags: LocalFlags{Staged: true}},
		"in the working tree": {stage: []string{"status"}},
		"staged, whole tree":  {stage: []string{"add", "-f", "sub"}},
		"its path alone":      {stage: []string{"status"}, flags: LocalFlags{Paths: []string{"sub"}}},
	} {
		t.Run(name, func(t *testing.T) {
			in := submoduleRepo(t)
			in.steps(t, tc.stage)
			bundle, err := in.fetchLocal(t, &tc.flags)
			if err != nil {
				t.Fatal(err)
			}
			requireSubmoduleShown(t, bundle)
			in.steps(t, []string{"add", "-f", "sub"}, []string{"commit", "-qm", "both"})
			in.requireCounts(t, bundle, "committed")
		})
	}
}

// The submodule's commit joins what the review shows of all other files, and
// takes nothing away: not an edit that git was told to overlook.
func TestSubmoduleCommitHidesNoOtherEdit(t *testing.T) {
	in := submoduleRepo(t)
	in.steps(t, []string{"update-index", "--assume-unchanged", "app.txt"})
	in.write(t, "app.txt", contentReviewed)
	bundle, err := in.fetchLocal(t, &LocalFlags{})
	if err != nil {
		t.Fatal(err)
	}
	requireSubmoduleShown(t, bundle)
	diff, err := os.ReadFile(filepath.Join(bundle, "full.diff"))
	if err != nil || !strings.Contains(string(diff), "+"+strings.SplitN(contentReviewed, "\n", 2)[0]) {
		t.Errorf("the review does not show the overlooked edit (%v):\n%s", err, diff)
	}
}

func submoduleRepo(t *testing.T) checkout {
	t.Helper()
	in, app := newCheckout(t)
	in.write(t, app, contentBase)
	commit := []string{"-C", "sub", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "next"}
	in.steps(t, []string{"init", "-q", "sub"}, commit, []string{"-c", "advice.addEmbeddedRepo=false", "add", "."})
	in.write(t, ".gitmodules", "[submodule \"sub\"]\n\tpath = sub\n\turl = ./sub\n\tignore = all\n")
	in.steps(t, []string{"add", ".gitmodules"}, []string{"commit", "-qm", "one"}, commit)
	return in
}

func requireSubmoduleShown(t *testing.T, bundle string) {
	t.Helper()
	diff, err := os.ReadFile(filepath.Join(bundle, "full.diff"))
	if err != nil || strings.Count(string(diff), "+Subproject commit") != 1 {
		t.Errorf("the review does not show the submodule's commit (%v):\n%s", err, diff)
	}
}

// An unrelated file of any size is compared by its id, so it never stands in a
// narrow review's way.
func TestHugeUnrelatedChangeLeavesANarrowReviewAlone(t *testing.T) {
	for name, flags := range map[string]*LocalFlags{"paths": {Paths: []string{"app.txt"}}, "scan": {Scan: []string{"app.txt"}}} {
		t.Run(name, func(t *testing.T) {
			in, app := newCheckout(t)
			t.Chdir(in.dir) // --scan is read where it is typed
			in.write(t, app, contentBase)
			in.write(t, "huge.txt", "small\n")
			in.steps(t, []string{"add", "."}, []string{"commit", "-qm", "one"})
			in.write(t, app, contentReviewed)
			in.write(t, "huge.txt", strings.Repeat("a line that repeats\n", 65<<20/20))
			bundle, err := in.fetchLocal(t, flags)
			if err != nil {
				t.Fatal(err)
			}
			in.requireCounts(t, bundle, "right after the fetch")
		})
	}
}

// An edit of the same size within the tick of the last `git add` looks
// unchanged to git, unless the index says that it is no newer than the file.
func TestAnEditInTheIndexsOwnTickIsSeen(t *testing.T) {
	in, name := newCheckout(t)
	app := in.at(name)
	tick := time.Now().Add(-time.Hour)
	inTick := func(path string) {
		if err := os.Chtimes(path, tick, tick); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(t, app, "one\n")
	inTick(app)
	in.steps(t, []string{"config", "core.trustctime", "false"}, []string{"add", "."}, []string{"commit", "-qm", "one"})
	inTick(in.at(".git/index"))
	if err := os.WriteFile(app, []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	inTick(app)
	state, err := reviewstate.Git{Cmdr: coreexec.Runner{}, Root: in.dir}.Capture(t.Context(), "HEAD", &reviewstate.Selection{})
	if err != nil {
		t.Fatal(err)
	}
	if state.Reviewed["app.txt"] == "" {
		t.Error("the edit is missing from what the review read")
	}
}

func TestADiffOverTheLimitSaysSo(t *testing.T) {
	t.Parallel()
	err := localDiffFail(t.TempDir(), "", &core.OutputCappedError{Stream: "stdout", Limit: 64 << 20})
	if err == nil || !strings.Contains(err.Error(), "output cap") || !strings.Contains(err.Error(), "-- <paths>") {
		t.Errorf("error = %v, want the limit and the way around it", err)
	}
}

// A path after -- is relative to where it is typed.
func TestPathsAreReadWhereTheyAreTyped(t *testing.T) {
	in, app := newCheckout(t)
	in.write(t, app, contentBase)
	if err := os.Mkdir(in.at("sub"), 0o750); err != nil {
		t.Fatal(err)
	}
	in.write(t, "sub/app.txt", contentBase)
	in.steps(t, []string{"add", "."}, []string{"commit", "-qm", "one"})
	in.write(t, app, contentOther)
	in.write(t, "sub/app.txt", contentReviewed)
	state, err := reviewstate.Git{Cmdr: coreexec.Runner{}, Root: in.at("sub")}.Capture(t.Context(), "HEAD", &reviewstate.Selection{Pathspecs: []string{"app.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Reviewed) != 1 || state.Reviewed["sub/app.txt"] == "" || len(state.Worktree) != 2 {
		t.Errorf("reviewed %v of %v, want sub/app.txt alone of two", state.Reviewed, state.Worktree)
	}
}
