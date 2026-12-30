package readcommon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func TestUntrackedPathsLeaveVerdictsOwnFilesOut(t *testing.T) {
	t.Parallel()
	got := readcommon.UntrackedPaths(".verdict/.gitignore\nroot.txt\n\"caf\\303\\251.txt\"\npkg/.verdict/config.json\npkg/new.txt\r\n\n")
	if want := []string{"root.txt", `"caf\303\251.txt"`, "pkg/new.txt"}; !slices.Equal(got, want) {
		t.Errorf("paths = %q, want %q", got, want)
	}
}

func TestUntrackedNoteCountsAllAndNamesThree(t *testing.T) {
	t.Parallel()
	for n, want := range map[int]string{
		0:  "",
		1:  "1 untracked file was not reviewed: f1",
		2:  "2 untracked files were not reviewed: f1, f2",
		25: "25 untracked files were not reviewed: f1, f2, f3 and 22 more",
	} {
		if got := noteOf(t, n); got != want {
			t.Errorf("%d files: note = %q, want %q", n, got, want)
		}
	}
	if got := readcommon.UntrackedNote(t.TempDir()); got != "" {
		t.Errorf("a bundle without source.json notes %q", got)
	}
}

func noteOf(t *testing.T, n int) string {
	t.Helper()
	dir, paths := t.TempDir(), make([]string, 0, n)
	for i := range n {
		paths = append(paths, fmt.Sprintf("f%d", i+1))
	}
	doc := jq.PrettyOrdered(jq.NewObj(readcommon.FieldUntracked, readcommon.UntrackedRecord(paths)))
	if err := os.WriteFile(filepath.Join(dir, "source.json"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return readcommon.UntrackedNote(dir)
}
