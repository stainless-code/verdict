package contenttree_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stainless-code/verdict/internal/contenttree"
)

// snapshotOf returns what a snapshot holds without what git needs for it.
func snapshotOf(t *testing.T, g contenttree.Git) (map[string]string, error) {
	t.Helper()
	dest := filepath.Join(t.TempDir(), "snap")
	if _, err := g.Snapshot(t.Context(), dest); err != nil {
		return nil, err
	}
	if err := os.Remove(filepath.Join(dest, ".git")); err != nil {
		t.Fatal(err)
	}
	return filesIn(t, dest), nil
}

func TestGitNeverReadsTheCheckoutForASnapshot(t *testing.T) {
	t.Parallel()
	eachSwap(t, func(t *testing.T, kind, what string) {
		t.Helper()
		root, g := convertedRepo(t, kind)
		started := false
		swap := sync.OnceFunc(swaps(t, root, kind)[what])
		g.Cmdr = beforeGit{do: func() { started = true; swap() }}
		got, err := snapshotOf(t, g)
		if err != nil || !started {
			t.Fatalf("git started = %t, err = %v", started, err)
		}
		requireInside(t, got, "d/e/a.x", converted[kind].want)
	})
}

// requireInside wants what the file began with, whatever its line endings are.
func requireInside(t *testing.T, got map[string]string, name, want string) {
	t.Helper()
	for file, body := range got {
		if strings.Contains(body, outside) {
			t.Errorf("%s holds a file that is not tracked", file)
		}
	}
	lf := func(s string) string { return strings.ReplaceAll(s, "\r", "") }
	if !strings.HasPrefix(lf(got[name]), lf(want)) {
		t.Errorf("the snapshot holds %q, want %q", got[name], want)
	}
}

func TestSnapshotRefusesAFolderSwappedForALink(t *testing.T) {
	t.Parallel()
	root, g := deepRepo(t)
	swapForLink(t, root, "conf", "deep/key.txt")
	if got, err := snapshotOf(t, g); err == nil || !strings.Contains(err.Error(), "conf/deep/key.txt") {
		t.Errorf("err = %v, want a refusal that names the file; the snapshot holds %q", err, got)
	}
}
