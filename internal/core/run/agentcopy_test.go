package run

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// manyFiles has more files in one folder than one goroutine takes at a time,
// folders in folders, and an executable.
func manyFiles() map[string]string {
	files := map[string]string{"empty.txt": "", "run.sh": "true\n"}
	for i := range 3 * folderBatch / 2 {
		files[fmt.Sprintf("flat/f%d.txt", i)] = fmt.Sprintf("file %d\n", i)
	}
	for i := range 40 {
		files[fmt.Sprintf("d%d/e%d/f/g.txt", i%7, i)] = strings.Repeat("g", i)
	}
	return files
}

// The copy is the first one, file by file, and the sums that later changes are
// compared with are those of what it holds.
func TestAnAgentsCopyHoldsWhatTheFirstOneDoes(t *testing.T) {
	t.Parallel()
	files := manyFiles()
	ws, root := fakeCanonical(t, files)
	v, strays := viewOf(t, ws, root)
	if len(v.tree) != len(files) {
		t.Errorf("%d files are noted, want %d", len(v.tree), len(files))
	}
	for rel, body := range files {
		requireCopied(t, ws, v, rel, body)
	}
	shut(t, v)
	wantStrays(t, strays())
}

func requireCopied(t *testing.T, ws *workspace, v *view, rel, body string) {
	t.Helper()
	first, err := os.Lstat(filepath.Join(ws.tree, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(v.cwd, filepath.FromSlash(rel))
	raw, err := os.ReadFile(name)
	if err != nil || string(raw) != body {
		t.Errorf("%s holds %q, %v", rel, raw, err)
	}
	got, err := os.Lstat(name)
	if err != nil || !got.ModTime().Equal(first.ModTime()) || got.Mode().Perm()&0o100 != first.Mode().Perm()&0o100 {
		t.Errorf("%s: %v, %v, want the time and the mode of %v", rel, got, err, first)
	}
	if was := v.tree[rel]; was.sum != sha256.Sum256([]byte(body)) || was.size != int64(len(body)) {
		t.Errorf("%s is noted with %d bytes and another sum", rel, was.size)
	}
}

// One file that cannot be read ends the whole copy, wherever it lies, and
// leaves nothing behind.
func TestAFileThatCannotBeReadEndsTheCopy(t *testing.T) {
	ws, root := fakeCanonical(t, manyFiles())
	at := filepath.Join(ws.tree, "d3", "e3", "f", "g.txt")
	whileCopied(t, at, func() {
		if err := errors.Join(os.Chmod(filepath.Dir(at), 0o700), os.Remove(at)); err != nil {
			t.Error(err)
		}
	})
	v, err := ws.open(t.Context(), bundleDir(root), here, 30)
	if err == nil {
		discardLater(t, v)
	}
	if err == nil || !strings.Contains(err.Error(), filepath.Join("e3", "f", "g.txt")) {
		t.Errorf("err = %v, want a refusal that names the file", err)
	}
	if left, err := filepath.Glob(filepath.Join(ws.base, "*")); err != nil || len(left) != 0 {
		t.Errorf("left behind: %q, %v", left, err)
	}
}

func TestNothingOfACopyCanBeWrittenButTheAnswer(t *testing.T) {
	t.Parallel()
	ws, root := fakeCanonical(t, manyFiles())
	v, _ := viewOf(t, ws, root)
	shut(t, v)
	if err := walkRel(v.cwd, func(p, rel string, d fs.DirEntry) error {
		if p == v.answer {
			return filepath.SkipDir
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if runtime.GOOS != goosWindows && info.Mode().Perm()&writeBits != 0 {
			t.Errorf("%s can be written: %v", rel, info.Mode())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
