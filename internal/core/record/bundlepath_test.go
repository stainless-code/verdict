package recordcore_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	recordcore "github.com/stainless-code/verdict/internal/core/record"
)

// TestIsBundleReviewComparesFilesNotSpellings pins which paths count as the
// bundle's own review.json: any spelling of that file, and nothing else.
//
// Break killed: a textual comparison reads the absolute and symlinked spellings
// as operator paths, which open without the FIFO guard.
func TestIsBundleReviewComparesFilesNotSpellings(t *testing.T) { //nolint:revive // one table of spellings and its symlink row
	root := t.TempDir()
	t.Chdir(root)
	for _, path := range []string{"state/7/review.json", "state/8/review.json"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cases := map[string]struct {
		dir, path string
		want      bool
	}{
		"same text":                {"state/7", "state/7/review.json", true},
		"unclean text":             {"state/7", "./state/8/../7/review.json", true},
		"absolute path":            {"state/7", filepath.Join(root, "state", "7", "review.json"), true},
		"absolute dir":             {filepath.Join(root, "state", "7"), "state/7/review.json", true},
		"absent, absolute path":    {"state/9", filepath.Join(root, "state", "9", "review.json"), true},
		"another bundle's review":  {"state/7", "state/8/review.json", false},
		"an operator's other file": {"state/7", "state/7/other.json", false},
	}
	if runtime.GOOS != "windows" { // creating a symlink needs a privilege there
		if err := os.Symlink(filepath.Join(root, "state"), "alias"); err != nil {
			t.Fatal(err)
		}
		cases["symlinked parent"] = struct {
			dir, path string
			want      bool
		}{"state/7", "alias/7/review.json", true}
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := recordcore.IsBundleReview(tc.dir, tc.path); got != tc.want {
				t.Errorf("IsBundleReview(%q, %q) = %v, want %v", tc.dir, tc.path, got, tc.want)
			}
		})
	}
}
