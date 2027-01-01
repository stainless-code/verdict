//go:build unix

package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// replacing has verdict replace a file of the bundle the first times its copy
// has looked at it and not yet opened it, as it does for the other one of two
// agents at once. It counts the looks.
func replacing(t *testing.T, file string, times int, replace func(t *testing.T, file string)) (looks *int) {
	t.Helper()
	restore := identityTaken
	t.Cleanup(func() { identityTaken = restore })
	looks = new(int)
	identityTaken = func(path string) {
		if path != file {
			return
		}
		*looks++
		if *looks <= times {
			replace(t, file)
		}
	}
	return looks
}

var newerTime = time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)

const newerBody = "newer, and longer than before"

func withNewer(t *testing.T, file string) {
	t.Helper()
	next := filepath.Join(t.TempDir(), "next")
	if err := os.WriteFile(next, []byte(newerBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(next, newerTime, newerTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, file); err != nil {
		t.Fatal(err)
	}
}

func TestAFileOfTheBundleReplacedMeanwhileIsLookedAtAgain(t *testing.T) {
	ws, root := fakeCanonical(t, map[string]string{"a.go": asWritten})
	file := filepath.Join(bundleDir(root), ".first")
	writeUnder(t, bundleDir(root), ".first", "x")
	looks := replacing(t, file, looksAtBundle-1, withNewer)
	v, strays := viewOf(t, ws, root)
	shut(t, v)
	raw, err := os.ReadFile(filepath.Join(v.bundle, ".first"))
	if err != nil || string(raw) != newerBody || *looks != looksAtBundle {
		t.Errorf("the copy has %q after %d looks (%v), want the newer file", raw, *looks, err)
	}
	was := v.seed[".first"]
	if was.size != int64(len(newerBody)) || !was.mtime.Equal(newerTime) {
		t.Errorf("noted as %d bytes of %v, want those of the newer file", was.size, was.mtime)
	}
	wantStrays(t, strays())
}

func TestAFileOfTheBundleThatIsReplacedEachTimeIsRefused(t *testing.T) {
	looks := refusesTheBundle(t, looksAtBundle, withNewer)
	if looks != looksAtBundle {
		t.Errorf("%d looks, want %d", looks, looksAtBundle)
	}
}

// Another look is for the next version of a file and for nothing else.
func TestALinkInPlaceOfAFileOfTheBundleIsRefusedAtOnce(t *testing.T) {
	looks := refusesTheBundle(t, 1, func(t *testing.T, file string) {
		t.Helper()
		other := filepath.Join(t.TempDir(), "other")
		if err := os.WriteFile(other, []byte(newerBody), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, file); err != nil {
			t.Skipf("no links here: %v", err)
		}
	})
	if looks != 1 {
		t.Errorf("%d looks got as far as opening it, want 1", looks)
	}
}

func TestAFolderInPlaceOfAFileOfTheBundleIsRefusedAtOnce(t *testing.T) {
	looks := refusesTheBundle(t, 1, func(t *testing.T, file string) {
		t.Helper()
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(file, 0o700); err != nil {
			t.Fatal(err)
		}
	})
	if looks != 1 {
		t.Errorf("%d looks got as far as opening it, want 1", looks)
	}
}

func refusesTheBundle(t *testing.T, times int, replace func(*testing.T, string)) (looks int) {
	t.Helper()
	ws, root := fakeCanonical(t, map[string]string{"a.go": asWritten})
	writeUnder(t, bundleDir(root), ".first", "x")
	counted := replacing(t, filepath.Join(bundleDir(root), ".first"), times, replace)
	v, err := ws.open(t.Context(), bundleDir(root), here, 30)
	if err == nil {
		discardLater(t, v)
	}
	if err == nil || !strings.Contains(err.Error(), ".first") {
		t.Errorf("open = %v, want a refusal that names the file", err)
	}
	return *counted
}
