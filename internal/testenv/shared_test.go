package testenv

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestPastSystemTempCoversWhatIsAbove pins that a TMPDIR of your own inside a
// shared one leaves the fixtures usable, and what a test makes still judged.
func TestPastSystemTempCoversWhatIsAbove(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("TMPDIR does not name the temp directory here")
	}
	shared := t.TempDir()
	private, beside := filepath.Join(shared, "private"), filepath.Join(shared, "beside")
	made := filepath.Join(private, "made")
	if err := errors.Join(os.MkdirAll(made, 0o700), os.Mkdir(beside, 0o700)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", private)
	judged := PastSystemTemp(func(string, fs.FileInfo) bool { return true })
	for dir, want := range map[string]bool{private: false, shared: false, "/": false, made: true, beside: true} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := judged(dir, info); got != want {
			t.Errorf("judged(%s) = %v, want %v", dir, got, want)
		}
	}
}
