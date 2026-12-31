package fetchcore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func claimedRound(t *testing.T, root string) (*fetchRunCtx, *[]string) {
	t.Helper()
	warnings := []string{}
	c := &fetchRunCtx{runner: &session{warnings: &warnings, repoRoot: root}}
	c.open = func() *core.RefusalError { return c.openRound(t.Context()) }
	if ref := c.claimBundleDir(root, filepath.Join(root, ".verdict", "state", "7")); ref != nil {
		t.Fatal(ref)
	}
	return c, &warnings
}

func writeBundleFile(t *testing.T, c *fetchRunCtx, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, name), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A review that was written during the fetch and cannot be set aside must not
// lie in a bundle that record takes for whole.
func TestABundleStaysInPartsWhileAReviewOfNoStateLiesInIt(t *testing.T) {
	t.Parallel()
	c, warnings := claimedRound(t, t.TempDir())
	writeBundleFile(t, c, "review.json")
	writeBundleFile(t, c, readcommon.EarlierRounds) // a file where the folder would be
	c.closeRound()
	if readcommon.FetchUnfinished("", c.dir) == nil {
		t.Error("record would take the review for one of this state")
	}
	if !strings.Contains(strings.Join(*warnings, "\n"), "until you fetch it again") {
		t.Errorf("warnings = %q, want the way on", *warnings)
	}
}

// Two fetches of a new bundle: the first creates it and refuses, the second
// waits for the lock meanwhile. It writes as soon as the lock is free, so what
// the first does after that would hit the second's files.
func TestARefusedFetchLeavesTheBundleOfTheNextAlone(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	first, _ := claimedRound(t, root)
	second := make(chan *fetchRunCtx)
	go func() {
		warnings := []string{}
		c := &fetchRunCtx{runner: &session{warnings: &warnings, repoRoot: root}, dir: first.dir, bundleRoot: root}
		if ref := c.openRound(t.Context()); ref != nil {
			t.Error(ref)
		} else if err := os.WriteFile(filepath.Join(c.dir, "full.diff"), nil, 0o600); err != nil {
			t.Error(err)
		}
		second <- c
	}()
	var next *fetchRunCtx
	release := first.round.release
	first.round.release = func() {
		release()
		next = <-second
	}
	first.abandonRound()
	next.closeRound()
	if _, err := os.Stat(filepath.Join(next.dir, "full.diff")); err != nil {
		t.Errorf("the second fetch lost its bundle: %v", err)
	}
}

func TestAFetchThatGotNoLockRemovesNothing(t *testing.T) {
	t.Parallel()
	c, _ := claimedRound(t, t.TempDir())
	late := &fetchRunCtx{runner: c.runner, dir: c.dir, bundleRoot: c.bundleRoot, createdDir: true}
	late.abandonRound()
	if !readcommon.IsDir(c.dir) {
		t.Error("the bundle that another fetch is at work in is gone")
	}
	c.closeRound()
}
