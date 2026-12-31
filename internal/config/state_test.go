package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureStateIgnore(t *testing.T) {
	root := t.TempDir()
	layout := NewLayout(root)
	if err := layout.EnsureStateIgnore(); err != nil {
		t.Fatalf("EnsureStateIgnore: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(root, ".verdict", ".gitignore"))
	if err != nil {
		t.Fatalf("read ignore: %v", err)
	}
	if string(raw) != "/state/\n/backtest/\n/index/\nincidents.jsonl.lock\nkb.jsonl.lock\nreverts.jsonl.lock\n" {
		t.Fatalf("ignore = %q", raw)
	}
	if err := layout.EnsureStateIgnore(); err != nil {
		t.Fatalf("second EnsureStateIgnore: %v", err)
	}
	raw, err = os.ReadFile(filepath.Join(root, ".verdict", ".gitignore"))
	if err != nil || string(raw) != "/state/\n/backtest/\n/index/\nincidents.jsonl.lock\nkb.jsonl.lock\nreverts.jsonl.lock\n" {
		t.Fatalf("ignore after second call = %q, err = %v", raw, err)
	}
}

func stateFixture(t *testing.T) (Layout, string) {
	t.Helper()
	root := t.TempDir()
	verdictDir := filepath.Join(root, ".verdict")
	if err := os.MkdirAll(verdictDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shared := "{\"schema_version\":\"1\"}\n"
	if err := os.WriteFile(filepath.Join(verdictDir, "config.json"), []byte(shared), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(verdictDir, ".gitignore"), []byte("dist/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return NewLayout(root), shared
}

func readIgnore(t *testing.T, layout Layout) string {
	t.Helper()
	raw, err := os.ReadFile(layout.GitignoreFile())
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestEnsureStateIgnoreRepairs(t *testing.T) {
	layout, _ := stateFixture(t)
	if err := layout.EnsureStateIgnore(); err != nil {
		t.Fatalf("EnsureStateIgnore: %v", err)
	}
	if got := readIgnore(t, layout); got != "dist/\n/state/\n/backtest/\n/index/\nincidents.jsonl.lock\nkb.jsonl.lock\n" {
		t.Fatalf("ignore = %q", got)
	}
}

func TestEnsureStateIgnorePreserves(t *testing.T) {
	layout, shared := stateFixture(t)
	if err := layout.EnsureStateIgnore(); err != nil {
		t.Fatalf("EnsureStateIgnore: %v", err)
	}
	kept, err := os.ReadFile(layout.ConfigFile())
	if err != nil || string(kept) != shared {
		t.Fatalf("shared config mutated: %q, err = %v", kept, err)
	}
}

func TestIsStateNegation(t *testing.T) {
	for _, tc := range []struct {
		line string
		want bool
	}{
		{"!state", true},
		{"!/state", true},
		{"!state/", true},
		{"!state/keep.json", true},
		{"!**", true},
		{"!**/", true},
		{"!**/**", true},
		{"!**/**/", true},
		{"!**/state", true},
		{"!**/**/state", true},
		{"!**/state/**", true},
		{"!*.json", false},
		{"!**/other", false},
		{"!state-notes", false},
		{"state", false},
	} {
		if got := isStateNegation(tc.line); got != tc.want {
			t.Errorf("isStateNegation(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

func TestEnsureStateIgnoreRefusesDeepStateNegation(t *testing.T) {
	root := t.TempDir()
	verdictDir := filepath.Join(root, ".verdict")
	if err := os.MkdirAll(verdictDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ignore := filepath.Join(verdictDir, ".gitignore")
	if err := os.WriteFile(ignore, []byte("dist/\n!**/state\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := NewLayout(root).EnsureStateIgnore()
	if err == nil {
		t.Fatal("EnsureStateIgnore accepted !**/state")
	}
	var serr *stateError
	if !errors.As(err, &serr) || !serr.operator {
		t.Fatalf("err = %v, want an operator refusal", err)
	}
	if !strings.Contains(err.Error(), "!**/state") {
		t.Fatalf("err = %v, want the offending line named", err)
	}
}

func TestLayoutPaths(t *testing.T) {
	root := filepath.Join("/repo", "")
	layout := NewLayout(root)
	for _, tc := range []struct {
		name string
		got  string
		want string
	}{
		{"config", layout.ConfigFile(), filepath.Join("/repo", ".verdict", "config.json")},
		{"state", layout.StateDir(), filepath.Join("/repo", ".verdict", "state")},
		{"ignore", layout.GitignoreFile(), filepath.Join("/repo", ".verdict", ".gitignore")},
	} {
		if tc.got != tc.want {
			t.Fatalf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

// Each checkout that has an ignore file already keeps it as it is.
func TestTheLoopFolderIgnoresItself(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".verdict"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := NewLayout(root).EnsureLoopDir(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, ".verdict", "loop", ".gitignore"))
	if err != nil || !strings.HasSuffix(string(raw), "\n*\n") {
		t.Errorf("ignore file = %q, %v; want one that keeps everything local", raw, err)
	}
	if _, err := os.Stat(filepath.Join(root, ".verdict", ".gitignore")); err == nil {
		t.Error("the shared ignore file was written")
	}
}
