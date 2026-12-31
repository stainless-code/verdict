package secretfiles

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/exclude"
)

// Git before 2.36 has only this list.
func TestAWorktreeListWithoutNULIsReadOnlyWhereItIsPlain(t *testing.T) {
	t.Parallel()
	const head, id = "HEAD 1111111111111111111111111111111111111111\n", "worktree /repo\n"
	main := id + head + "branch refs/heads/main\n\n"
	for listed, want := range map[string][]string{
		"":   nil,
		main: {"/repo"},
		"worktree /bare.git\nbare\n\n" + "worktree /a b\n" + head + "detached\nlocked on a disk\nprunable gone\n\n" + main: {"/bare.git", "/a b", "/repo"},
	} {
		if got, err := worktreeLines(listed); err != nil || !slices.Equal(got, want) {
			t.Errorf("worktreeLines(%q) = %q, %v, want %q", listed, got, err, want)
		}
	}
	for _, listed := range []string{
		main + "worktree /linked\ntree\n" + head + "detached\n\n",
		main + "worktree /linked\n\ntree\n" + head + "detached\n\n",
		main + "worktree /cut",
	} {
		_, err := worktreeLines(listed)
		if _, unhidden := errors.AsType[*UnhiddenError](err); !unhidden {
			t.Errorf("worktreeLines(%q) = %v, want a refusal", listed, err)
		}
	}
}

func TestAWalkStopsAtItsTime(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("KEY=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	soon := secretWalk{rules: exclude.Secrets(), root: root, until: time.Now().Add(time.Minute), keep: func(string) bool { return false }}
	late := soon
	late.until = time.Now().Add(-time.Second)
	if err := errors.Join(filepath.WalkDir(root, soon.visit), filepath.WalkDir(root, late.visit)); err != nil {
		t.Fatal(err)
	}
	if soon.late || len(soon.found) != 1 || !late.late || len(late.found) != 0 {
		t.Errorf("in time: late = %t, found %q; too late: late = %t, found %q", soon.late, soon.found, late.late, late.found)
	}
}

// The seatbelt rule of a checkout names its secret files and review folders,
// and leaves what the reader works with.
func TestTheSeatbeltRuleNamesWhatIsHidden(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Seatbelt, and verdict builds no rule there")
	}
	c := &Checkout{Roots: []string{"/repo"}, States: []string{"/repo/.verdict/state"}}
	except, err := Except([]string{"/repo/node_modules"})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := errors.Join(c.SeatbeltStates(&b), c.SeatbeltFiles(&b, except)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"(deny file-read* (regex ", "(deny file-read* (require-all (require-any ", "(require-not (regex ", "/node_modules"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the rule does not say %q:\n%s", want, b.String())
		}
	}
}

func TestARepositoryWhoseWorktreesGitCannotListIsRefused(t *testing.T) {
	t.Parallel()
	silent := func(context.Context, string, ...string) string { return "" }
	repo, plain := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Of(t.Context(), silent, repo, "", "the agent"); err == nil {
		t.Error("the other worktrees stay readable, and nobody is told")
	}
	if _, err := Of(t.Context(), silent, plain, "", "the agent"); err != nil {
		t.Errorf("a folder outside every checkout is refused: %v", err)
	}
}
