package archtest

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const setupArmsTestBinary = "Verdict: os.Args[0]"

func TestBenchFixturesNeverRunTheTestBinary(t *testing.T) {
	t.Parallel()
	for _, path := range benchTestFiles(t) {
		for _, at := range armingLines(t, path) {
			t.Errorf("%s arms a fixture run at the test binary: %s", path, at)
		}
	}
}

func benchTestFiles(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(moduleRoot(t), "bench", "runner", "*_test.go"))
	if err != nil {
		t.Fatalf("glob bench/runner tests: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("no bench/runner test files: the guard would pass forever")
	}
	return paths
}

func armingLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var found []string
	at := 0
	for line := range strings.SplitSeq(string(raw), "\n") {
		at++
		if strings.Contains(line, setupArmsTestBinary) {
			found = append(found, strconv.Itoa(at)+": "+strings.TrimSpace(line))
		}
	}
	return found
}
