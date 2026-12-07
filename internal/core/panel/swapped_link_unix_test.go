//go:build unix

package panelcore

import (
	"os"
	"path/filepath"
	"testing"
)

// TestALinkToNothingIsNoAbsentPanelInput proves verifier verdicts, and a
// digested artifact, linked to nothing are errors, not absent ones.
func TestALinkToNothingIsNoAbsentPanelInput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "verification"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{filepath.Join("verification", "verdicts.json"), "round"} {
		if err := os.Symlink("gone", filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if file, _, err := Load(dir, "head", nil); err == nil {
		t.Errorf("Load = %v, want the link refused", file)
	}
	if digest, err := sealedFileDigest(dir, "round/review.json"); err == nil {
		t.Errorf("sealedFileDigest = %q, want the link refused", digest)
	}
}
