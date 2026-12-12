package kb

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const parallelAppendWait = time.Minute

func TestAppendRowKeepsEveryParallelAppend(t *testing.T) {
	restore := lockWait
	lockWait = parallelAppendWait
	t.Cleanup(func() { lockWait = restore })
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".verdict"), 0o755); err != nil {
		t.Fatal(err)
	}
	const appends = 16
	appendInParallel(t, dir, appends)
	want := make([]string, 0, appends)
	for i := range appends {
		want = append(want, fmt.Sprintf(`{"id":"rec-%02d","status":"active"}`, i))
	}
	if got := storedLines(t, dir); !slices.Equal(got, want) {
		t.Fatalf("parallel appends kept %d rows; want %d\n%s", len(got), appends, strings.Join(got, "\n"))
	}
	ignore, err := os.ReadFile(filepath.Join(dir, ".verdict", ".gitignore"))
	if err != nil {
		t.Fatalf("read ignore: %v", err)
	}
	if got := strings.Count(string(ignore), "kb.jsonl.lock\n"); got != 1 {
		t.Fatalf("ignore carries the lock line %d times; want 1\n%s", got, ignore)
	}
}

func appendInParallel(t *testing.T, dir string, appends int) {
	t.Helper()
	errs := make([]error, appends)
	var wg sync.WaitGroup
	for i := range appends {
		wg.Go(func() {
			errs[i] = AppendRow(dir, fmt.Sprintf(`{"id":"rec-%02d","status":"active"}`+"\n", i))
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
}

func storedLines(t *testing.T, dir string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, ".verdict", "kb.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	slices.Sort(lines)
	return lines
}
