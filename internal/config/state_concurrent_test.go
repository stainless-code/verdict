package config

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var stateLines = []string{
	gitignoreStateLine, gitignoreBacktestLine, gitignoreIndexLine,
	gitignoreIncidentLock, gitignoreKBLock, gitignoreRevertLock,
}

func TestEnsureStateIgnoreKeepsOneContractAcrossWriters(t *testing.T) {
	root := t.TempDir()
	repeatWriters(t, root)
	raw, err := os.ReadFile(filepath.Join(root, ".verdict", ".gitignore"))
	if err != nil {
		t.Fatalf("read ignore: %v", err)
	}
	for _, line := range stateLines {
		if got := strings.Count(string(raw), line); got != 1 {
			t.Fatalf("ignore carries %q %d times; want 1\n%s", line, got, raw)
		}
	}
}

func repeatWriters(t *testing.T, root string) {
	t.Helper()
	const writers = 16
	errs := make([]*stateError, writers)
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() { errs[i] = NewLayout(root).EnsureStateIgnore() })
	}
	wg.Wait()
	for i, serr := range errs {
		if serr != nil {
			t.Fatalf("writer %d: %v", i, serr)
		}
	}
}

func TestEnsureStateIgnoreLeavesAPresentContractAlone(t *testing.T) {
	root := t.TempDir()
	layout := NewLayout(root)
	if serr := layout.EnsureStateIgnore(); serr != nil {
		t.Fatalf("EnsureStateIgnore: %v", serr)
	}
	stamp := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	ignore := layout.GitignoreFile()
	if err := os.Chtimes(ignore, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if serr := layout.EnsureStateIgnore(); serr != nil {
		t.Fatalf("second EnsureStateIgnore: %v", serr)
	}
	info, err := os.Stat(ignore)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(stamp) {
		t.Fatalf("ignore mtime = %s; want the untouched %s", info.ModTime(), stamp)
	}
}
