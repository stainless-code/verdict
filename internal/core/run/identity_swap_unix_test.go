//go:build unix

package run

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

// recreateAt makes path anew once, between the taking of its identity and the
// check against it. It is not for parallel tests: it replaces the seam every
// copy and settlement passes through.
func recreateAt(t *testing.T, path string) {
	t.Helper()
	restore := identityTaken
	staged := false
	t.Cleanup(func() {
		identityTaken = restore
		if !staged {
			t.Errorf("%s was never checked", path)
		}
	})
	identityTaken = func(at string) {
		if at == path && !staged {
			staged = true
			testenv.Recreate(t, path)
		}
	}
}

// TestCopyRefusesAFileMadeAgainAfterTheWalkSawIt proves the copy into a view
// takes only the very file it first saw.
func TestCopyRefusesAFileMadeAgainAfterTheWalkSawIt(t *testing.T) {
	src, dst := mustResolve(t, t.TempDir()), t.TempDir()
	writeUnder(t, src, "a.go", originalMain)
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(src, "a.go")
	recreateAt(t, at)
	err = copyEntry(at, filepath.Join(dst, "a.go"), "a.go", entries[0], map[string]stamp{},
		func(string, int64) bool { return false })
	if err == nil || !strings.Contains(err.Error(), "changed while it was copied") {
		t.Errorf("copyEntry = %v, want the changed file refused", err)
	}
}

// TestPinnedDirRefusesADirectoryMadeAgain proves the directory opened is the
// one checked.
func TestPinnedDirRefusesADirectoryMadeAgain(t *testing.T) {
	dir := filepath.Join(mustResolve(t, t.TempDir()), "bundle")
	writeUnder(t, dir, "review.json", reviewDoc)
	recreateAt(t, dir)
	root, err := pinnedDir(dir)
	if err == nil {
		_ = root.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "changed while it was opened") {
		t.Errorf("pinnedDir = %v, want the new directory refused", err)
	}
}

// TestAViewAncestorMadeAgainIsNamedReplaced proves a directory above the
// bundle copy removed and made again does not pass for the one pinned.
func TestAViewAncestorMadeAgainIsNamedReplaced(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{".verdict", ".verdict/state"} {
		ws, root := fakeCanonical(t, map[string]string{"src/main.go": originalMain})
		v, err := ws.open(t.Context(), bundleDir(root), here, expectedArtifacts(here, reviewFile, nil), 30)
		if err != nil {
			t.Fatal(err)
		}
		testenv.Recreate(t, filepath.Join(v.cwd, filepath.FromSlash(rel)))
		if got := v.replaced(); got != rel {
			t.Errorf("replaced() = %q, want %q", got, rel)
		}
		if err := v.discard(); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSettlementRefusesAFileMadeAgainAfterTheWalkSawIt proves an artifact is
// copied back, and a tree file taken as unchanged, only as the very file the
// walk saw.
func TestSettlementRefusesAFileMadeAgainAfterTheWalkSawIt(t *testing.T) {
	artifact := bundleRelTest + "/" + reviewFile
	for _, tc := range []struct{ name, rel, want string }{
		{name: "artifact", rel: artifact, want: artifact + " (replaced while it was read)"},
		{name: "tree file", rel: "src/main.go", want: "src/main.go"},
	} {
		t.Run(tc.name, func(t *testing.T) { assertSettledRefuses(t, tc.rel, tc.want) })
	}
}

// assertSettledRefuses settles a view whose file at rel is made again while it
// is settled, and proves want is all that is named.
func assertSettledRefuses(t *testing.T, rel, want string) {
	t.Helper()
	ws, root := fakeCanonical(t, map[string]string{"src/main.go": originalMain})
	bundle := bundleDir(root)
	expect := expectedArtifacts(here, reviewFile, nil)
	v, err := ws.open(t.Context(), bundle, here, expect, 30)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.closeRoot)
	writeUnder(t, v.bundle, reviewFile, reviewDoc)
	recreateAt(t, filepath.Join(v.cwd, filepath.FromSlash(rel)))
	s := v.settle(bundle, expect)
	if got := slices.Concat(s.refused, s.strays); !slices.Equal(got, []string{want}) {
		t.Errorf("settled = %v, want %q", got, want)
	}
}

// bundleRelTest is the fixture bundle's path in a view.
const bundleRelTest = ".verdict/state/" + prNumber
