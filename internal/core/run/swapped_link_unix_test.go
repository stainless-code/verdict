//go:build unix

package run

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
)

// TestALinkToNothingIsNoAbsentSnapshotFile proves a bundle, or a directory in
// it, linked to nothing refuses instead of being recorded as absent.
func TestALinkToNothingIsNoAbsentSnapshotFile(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	bundle, inside := filepath.Join(base, "bundle"), filepath.Join(base, "inside")
	if err := os.Symlink(filepath.Join(base, "gone"), bundle); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("gone", filepath.Join(inside, "round")); err != nil {
		t.Fatal(err)
	}
	refusesSnapshot(t, bundle, "full.diff")
	refusesSnapshot(t, inside, "round/review.json")
	if digest, ref := snapshotFileDigest(inside, "full.diff"); ref != nil || digest != snapshotAbsent {
		t.Errorf("a missing file = %q, %v, want it recorded as absent", digest, ref)
	}
}

// refusesSnapshot fails unless neither snapshot read accepts name below dir.
func refusesSnapshot(t *testing.T, dir, name string) {
	t.Helper()
	if digest, ref := snapshotFileDigest(dir, name); ref == nil {
		t.Errorf("snapshotFileDigest(%s) = %q, want a refusal", name, digest)
	}
	if raw, ref := snapshotBytes(dir, name); ref == nil {
		t.Errorf("snapshotBytes(%s) = %q, want a refusal", name, raw)
	}
}

// TestALinkToNothingIsNoMissingSpendLedger proves spend receipts linked to
// nothing are not read as none spent.
func TestALinkToNothingIsNoMissingSpendLedger(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.Symlink("gone", filepath.Join(dir, "budget.json")); err != nil {
		t.Fatal(err)
	}
	if ledger, err := spend.ReadLedger(dir); err == nil {
		t.Errorf("ReadLedger = %v, want the link named as a problem", ledger)
	}
}

// TestASeedChangingUnderTheOpenIsRetried proves the open's own refusal of a
// seed that went away is the rewrite openSeed retries, not a failed launch.
func TestASeedChangingUnderTheOpenIsRetried(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeUnder(t, dir, "seed", "token")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	before, err := root.Lstat("seed")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Remove("seed"); err != nil {
		t.Fatal(err)
	}
	got := swappedSeed(root, "seed", before, readcommon.ErrSymlinkPath)
	if !errors.Is(got, errSeedChanged) || errors.Is(got, fs.ErrNotExist) {
		t.Errorf("swappedSeed = %v, want %v", got, errSeedChanged)
	}
}
