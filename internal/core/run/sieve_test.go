package run

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/contenttree"
)

func emptySieve(t *testing.T) *sieve {
	t.Helper()
	rule, err := newWithheld(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return newSieve(t.TempDir(), rule)
}

func TestSieveKeepsStateAndGitOutWhateverTheirCase(t *testing.T) {
	t.Parallel()
	s := emptySieve(t)
	for name, want := range map[string]bool{
		".verdict/state/42/validation.json": false, ".Verdict/State/42/x.json": false, ".verdict": false,
		"sub/.git/config": false, "sub/.GIT/config": false, ".verdict/notes.md": true, ".verdictory": true, "src/git/x.go": true,
	} {
		if got := s.take(contenttree.File{Path: name}); got != want {
			t.Errorf("%s: taken = %t, want %t", name, got, want)
		}
	}
}

func TestSieveAsksTheFilesystemForFoldedNames(t *testing.T) {
	t.Parallel()
	s := emptySieve(t)
	const ligature = "bun\ufb01g.toml"
	writeUnder(t, s.root, ligature, "preload = []\n")
	_, err := os.Lstat(filepath.Join(s.root, "bunfig.toml"))
	folds := err == nil
	if taken := s.take(contenttree.File{Path: ligature}); taken == folds {
		t.Errorf("%s taken = %t on a filesystem that folds it = %t", ligature, taken, folds)
	}
}

// The checkout's filesystem has two files, and that of the copy one.
func TestSieveRefusesANameTheCopyWouldKnowAsConfiguration(t *testing.T) {
	t.Parallel()
	const ligature = "bun\ufb01g.toml"
	s := emptySieve(t)
	if !s.take(contenttree.File{Path: "sub/" + ligature}) {
		t.Fatalf("%s is configuration in the checkout already", ligature)
	}
	copied := t.TempDir()
	if err := s.missed(copied); err != nil {
		t.Errorf("refused where it is no configuration: %v", err)
	}
	writeUnder(t, copied, filepath.Join("sub", ligature), "x\n")
	if _, err := os.Lstat(filepath.Join(copied, "sub", "bunfig.toml")); err != nil {
		if err := os.Link(filepath.Join(copied, "sub", ligature), filepath.Join(copied, "sub", "bunfig.toml")); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.missed(copied); err == nil {
		t.Error("a copy that holds agent configuration was accepted")
	}
}
