package query

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestListBundlesRefusesAFileStore(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".verdict"), 0o755); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, ".verdict", "state")
	if err := os.WriteFile(state, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	layer := New(Snapshot{Roots: []Root{{Path: root}}}, Options{
		Stat:    os.Stat,
		ReadDir: func(string) ([]os.DirEntry, error) { return nil, fs.ErrNotExist },
	})
	view := layer.Roots(t.Context())
	if len(view.Errors) != 1 {
		t.Fatalf("errors = %+v; want one corrupt-store row", view.Errors)
	}
	want := "bundle store " + filepath.ToSlash(state) + " is not a directory (move the file aside and re-fetch to rebuild the store)"
	if view.Errors[0].Code != "corrupt-store" || view.Errors[0].Message != want {
		t.Errorf("error row = %+v; want corrupt-store with %q", view.Errors[0], want)
	}
}
