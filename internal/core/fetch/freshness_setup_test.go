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

type gitFunc = func(args ...string) (string, error)

// setup is a checkout in which git commits other bytes than the disk holds, or
// overlooks an edit.
type setup struct {
	prepare func(t *testing.T, git gitFunc)
	edit    func(t *testing.T, git gitFunc)
	name    string
	unix    bool
}

var setups = []setup{
	{name: "plain", edit: editApp("reviewed\n")},
	{
		name: "line endings", edit: editApp("reviewed\r\nin two lines\r\n"),
		prepare: func(t *testing.T, _ gitFunc) {
			t.Helper()
			mustWrite(t, ".gitattributes", "*.txt text\n")
		},
	},
	{
		name: "a filter such as git-lfs", edit: editApp("reviewed\n"),
		prepare: func(t *testing.T, git gitFunc) {
			t.Helper()
			mustWrite(t, ".gitattributes", "*.big filter=pointer\n")
			mustWrite(t, "untouched.big", "heavy\n")
			gitSteps(t, git, []string{"config", "filter.pointer.clean", "tr a-z A-Z"}, []string{"config", "filter.pointer.required", "true"})
		},
	},
	{
		name: "an executable git takes for none", unix: true, edit: editApp("reviewed\n"),
		prepare: func(t *testing.T, git gitFunc) {
			t.Helper()
			gitSteps(t, git, []string{"config", "core.fileMode", "false"})
			mustWrite(t, "tool.sh", "true\n")
			if err := os.Chmod("tool.sh", 0o755); err != nil {
				t.Fatal(err)
			}
		},
	},
	{
		name: "line endings set in the environment", edit: editApp("reviewed\r\nin two lines\r\n"),
		prepare: func(t *testing.T, _ gitFunc) {
			t.Helper()
			t.Setenv("GIT_CONFIG_COUNT", "1")
			t.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
			t.Setenv("GIT_CONFIG_VALUE_0", "input")
		},
	},
	{name: "an edit under assume-unchanged", edit: editHidden("--assume-unchanged")},
	{name: "an edit under skip-worktree", edit: editHidden("--skip-worktree")},
}

func editApp(content string) func(*testing.T, gitFunc) {
	return func(t *testing.T, _ gitFunc) {
		t.Helper()
		mustWrite(t, "app.txt", content)
	}
}

func editHidden(bit string) func(*testing.T, gitFunc) {
	return func(t *testing.T, git gitFunc) {
		t.Helper()
		mustWrite(t, "app.txt", contentReviewed)
		gitSteps(t, git, []string{"update-index", bit, "local.cfg"})
		mustWrite(t, "local.cfg", "my own setting\n")
	}
}

func TestStagingAndCommittingWhatWasReadKeepsTheReview(t *testing.T) {
	for _, at := range setups {
		if at.unix && runtime.GOOS == "windows" {
			continue
		}
		t.Run(at.name+"/worktree", func(t *testing.T) { keepsThroughTheDay(t, &at, &LocalFlags{}) })
		t.Run(at.name+"/scan", func(t *testing.T) { keepsThroughTheDay(t, &at, &LocalFlags{Scan: []string{"app.txt"}}) })
	}
}

func keepsThroughTheDay(t *testing.T, at *setup, flags *LocalFlags) {
	t.Helper()
	git, app := scratchRepo(t)
	mustWrite(t, app, contentBase)
	mustWrite(t, "local.cfg", "the shared setting\n")
	if at.prepare != nil {
		at.prepare(t, git)
	}
	gitSteps(t, git, []string{"add", "-A"}, []string{"commit", "-qm", "one"})
	at.edit(t, git)
	bundle, err := fetchLocal(t, flags)
	if err != nil {
		t.Fatal(err)
	}
	// run asks through a commander that merges what git warns about into stdout.
	if ref := gateOf(t, bundle, coreexec.Watchdog{}); ref != nil {
		t.Errorf("right after the fetch: %s", ref.Message)
	}
	gitSteps(t, git, []string{"add", "-A"})
	requireCounts(t, bundle, "staged")
	gitSteps(t, git, []string{"commit", "-qm", "reviewed"})
	requireCounts(t, bundle, "committed")
	mustWrite(t, app, contentOther)
	if ref := gateOf(t, bundle, coreexec.Runner{}); ref == nil {
		t.Error("an edit afterwards still counts")
	}
}

func requireCounts(t *testing.T, bundle, when string) {
	t.Helper()
	if ref := gateOf(t, bundle, coreexec.Runner{}); ref != nil {
		t.Errorf("%s: %s", when, ref.Message)
	}
}

func gateOf(t *testing.T, bundle string, runner core.Commander) *core.RefusalError {
	t.Helper()
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return readcommon.CheckLocalGate(t.Context(), runner, root, bundle)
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
			git := submoduleRepo(t)
			gitSteps(t, git, tc.stage)
			bundle, err := fetchLocal(t, &tc.flags)
			if err != nil {
				t.Fatal(err)
			}
			requireSubmoduleShown(t, bundle)
			gitSteps(t, git, []string{"add", "-f", "sub"}, []string{"commit", "-qm", "both"})
			requireCounts(t, bundle, "committed")
		})
	}
}

// The submodule's commit joins what the review shows of all other files, and
// takes nothing away: not an edit that git was told to overlook.
func TestSubmoduleCommitHidesNoOtherEdit(t *testing.T) {
	git := submoduleRepo(t)
	gitSteps(t, git, []string{"update-index", "--assume-unchanged", "app.txt"})
	mustWrite(t, "app.txt", contentReviewed)
	bundle, err := fetchLocal(t, &LocalFlags{})
	if err != nil {
		t.Fatal(err)
	}
	requireSubmoduleShown(t, bundle)
	diff, err := os.ReadFile(filepath.Join(bundle, "full.diff"))
	if err != nil || !strings.Contains(string(diff), "+"+strings.SplitN(contentReviewed, "\n", 2)[0]) {
		t.Errorf("the review does not show the overlooked edit (%v):\n%s", err, diff)
	}
}

func submoduleRepo(t *testing.T) func(...string) (string, error) {
	t.Helper()
	git, app := scratchRepo(t)
	mustWrite(t, app, contentBase)
	commit := []string{"-C", "sub", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "next"}
	gitSteps(t, git, []string{"init", "-q", "sub"}, commit, []string{"-c", "advice.addEmbeddedRepo=false", "add", "."})
	mustWrite(t, ".gitmodules", "[submodule \"sub\"]\n\tpath = sub\n\turl = ./sub\n\tignore = all\n")
	gitSteps(t, git, []string{"add", ".gitmodules"}, []string{"commit", "-qm", "one"}, commit)
	return git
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
			git, app := scratchRepo(t)
			mustWrite(t, app, contentBase)
			mustWrite(t, "huge.txt", "small\n")
			gitSteps(t, git, []string{"add", "."}, []string{"commit", "-qm", "one"})
			mustWrite(t, app, contentReviewed)
			mustWrite(t, "huge.txt", strings.Repeat("a line that repeats\n", 65<<20/20))
			bundle, err := fetchLocal(t, flags)
			if err != nil {
				t.Fatal(err)
			}
			requireCounts(t, bundle, "right after the fetch")
		})
	}
}

// An edit of the same size within the tick of the last `git add` looks
// unchanged to git, unless the index says that it is no newer than the file.
func TestAnEditInTheIndexsOwnTickIsSeen(t *testing.T) {
	git, app := scratchRepo(t)
	tick := time.Now().Add(-time.Hour)
	inTick := func(path string) {
		if err := os.Chtimes(path, tick, tick); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(t, app, "one\n")
	inTick(app)
	gitSteps(t, git, []string{"config", "core.trustctime", "false"}, []string{"add", "."}, []string{"commit", "-qm", "one"})
	inTick(filepath.Join(".git", "index"))
	if err := os.WriteFile(app, []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	inTick(app)
	state, err := reviewstate.Git{Cmdr: coreexec.Runner{}, Root: "."}.Capture(t.Context(), "HEAD", &reviewstate.Selection{})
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
	git, app := scratchRepo(t)
	mustWrite(t, app, contentBase)
	if err := os.Mkdir("sub", 0o750); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, "sub/app.txt", contentBase)
	gitSteps(t, git, []string{"add", "."}, []string{"commit", "-qm", "one"})
	mustWrite(t, app, contentOther)
	mustWrite(t, "sub/app.txt", contentReviewed)
	t.Chdir("sub")
	state, err := reviewstate.Git{Cmdr: coreexec.Runner{}, Root: "."}.Capture(t.Context(), "HEAD", &reviewstate.Selection{Pathspecs: []string{"app.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Reviewed) != 1 || state.Reviewed["sub/app.txt"] == "" || len(state.Worktree) != 2 {
		t.Errorf("reviewed %v of %v, want sub/app.txt alone of two", state.Reviewed, state.Worktree)
	}
}
