package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

func symlinkFixture(t *testing.T, target string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Symlink(target, filepath.Join(root, VerdictDir)); err != nil {
		t.Fatalf("symlink .verdict: %v", err)
	}
	return root
}

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func escapeFixture(t *testing.T) string {
	t.Helper()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "marker.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	return outside
}

func assertUntouched(t *testing.T, dir string) {
	t.Helper()
	if got := dirEntries(t, dir); len(got) != 1 || got[0] != "marker.txt" {
		t.Fatalf("%s gained files: %v", dir, got)
	}
}

func assertSymlinkOrEscapeRefusal(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s followed the link", what)
	}
	if !strings.Contains(err.Error(), "symlink") && !strings.Contains(err.Error(), "outside the repository") {
		t.Fatalf("error = %q, want a symlink or escape refusal", err)
	}
}

func TestEnsureStateIgnoreRefusesVerdictSymlinkOutside(t *testing.T) {
	outside := escapeFixture(t)
	root := symlinkFixture(t, outside)
	assertSymlinkOrEscapeRefusal(t, NewLayout(root).EnsureStateIgnore(), "EnsureStateIgnore")
	assertUntouched(t, outside)
}

func TestEnsureStateIgnoreRefusesVerdictSymlinkInside(t *testing.T) {
	r := symlinkInside(t)
	if err := NewLayout(r).EnsureStateIgnore(); err == nil {
		t.Fatal("EnsureStateIgnore wrote through an in-repository .verdict symlink")
	} else if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("error = %q, want it to name the symlink", err)
	}
	if got := dirEntries(t, filepath.Join(r, "elsewhere")); len(got) != 0 {
		t.Fatalf("link target gained files: %v", got)
	}
}

func symlinkInside(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	inner := filepath.Join(root, "elsewhere")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inner, filepath.Join(root, VerdictDir)); err != nil {
		t.Fatalf("symlink .verdict: %v", err)
	}
	return root
}

func TestEnsureStateIgnoreRefusesGitignoreSymlink(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, VerdictDir), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "shared-ignore")
	if err := os.WriteFile(target, []byte("*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, GitignorePath)); err != nil {
		t.Fatalf("symlink ignore: %v", err)
	}
	if err := NewLayout(root).EnsureStateIgnore(); err == nil {
		t.Fatal("EnsureStateIgnore wrote through a symlinked ignore file")
	} else if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("error = %q, want it to name the symlink", err)
	}
	kept, err := os.ReadFile(target)
	if err != nil || string(kept) != "*.log\n" {
		t.Fatalf("link target modified: %q, err = %v", kept, err)
	}
}

func TestEnsureStateDirRefusesStateSymlink(t *testing.T) {
	outside := escapeFixture(t)
	layout := NewLayout(t.TempDir())
	if err := layout.EnsureStateIgnore(); err != nil {
		t.Fatalf("EnsureStateIgnore: %v", err)
	}
	if err := os.Symlink(outside, layout.StateDir()); err != nil {
		t.Fatalf("symlink state: %v", err)
	}
	assertSymlinkOrEscapeRefusal(t, layout.EnsureStateDir(), "EnsureStateDir")
	assertUntouched(t, outside)
}

func symlinkedBundleFixture(t *testing.T, name string) (Layout, string) {
	t.Helper()
	root := t.TempDir()
	layout := NewLayout(root)
	if err := layout.EnsureStateDir(); err != nil {
		t.Fatalf("EnsureStateDir: %v", err)
	}
	target := filepath.Join(root, "elsewhere")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(layout.StateDir(), name)); err != nil {
		t.Skipf("this platform cannot create symlinks here: %v", err)
	}
	return layout, target
}

func bundleSymlinkMessage(name string) string {
	return filepath.Join(VerdictDir, StateDirName, name) + " is a symlink: refusing to write through it" +
		"; replace the link with a real file or directory, then re-run"
}

func TestRefuseBundleSymlinkRefusesALinkedBundle(t *testing.T) {
	layout, target := symlinkedBundleFixture(t, "local-mine")
	serr := layout.RefuseBundleSymlink("local-mine")
	if serr == nil {
		t.Fatal("RefuseBundleSymlink accepted a symlinked bundle directory")
	}
	want := bundleSymlinkMessage("local-mine")
	if ref := serr.Refusal(); ref == nil || ref.Code != CodeBadConfig || ref.Message != want {
		t.Fatalf("refusal = %v, want %s: %s", ref, CodeBadConfig, want)
	}
	if got := dirEntries(t, target); len(got) != 0 {
		t.Fatalf("link target gained files: %v", got)
	}
}

func TestEnsureBundleDirRefusesALinkedBundle(t *testing.T) {
	layout, target := symlinkedBundleFixture(t, "local-mine")
	serr := layout.EnsureBundleDir("local-mine")
	if serr == nil {
		t.Fatal("EnsureBundleDir accepted a symlinked bundle directory")
	}
	if ref := serr.Refusal(); ref == nil || ref.Message != bundleSymlinkMessage("local-mine") {
		t.Fatalf("refusal = %v, want the symlink message", ref)
	}
	if got := dirEntries(t, target); len(got) != 0 {
		t.Fatalf("link target gained files: %v", got)
	}
}

func TestRefuseBundleSymlinkCreatesNothing(t *testing.T) {
	layout := NewLayout(t.TempDir())
	if err := layout.EnsureStateDir(); err != nil {
		t.Fatalf("EnsureStateDir: %v", err)
	}
	if serr := layout.RefuseBundleSymlink("local-mine"); serr != nil {
		t.Fatalf("RefuseBundleSymlink on an absent bundle: %v", serr)
	}
	if got := dirEntries(t, layout.StateDir()); len(got) != 1 || got[0] != ".gitignore" {
		t.Fatalf("state dir = %v, want only the generated ignore layer", got)
	}
}

func TestEnsureStateIgnoreRefusesStateNegations(t *testing.T) {
	for _, line := range []string{"!/state/", "!state", "!/state", "!st*", "!*", "!**", "!state/*"} {
		t.Run(line, func(t *testing.T) {
			assertNegationRefused(t, line)
		})
	}
}

func assertNegationRefused(t *testing.T, line string) {
	t.Helper()
	layout, before := negationFixture(t, line)
	if err := layout.EnsureStateIgnore(); err == nil {
		t.Fatalf("EnsureStateIgnore honored negation %q", line)
	} else if !strings.Contains(err.Error(), line) {
		t.Fatalf("error = %q, want it to name %q", err, line)
	}
	kept, rerr := os.ReadFile(layout.GitignoreFile())
	if rerr != nil || string(kept) != before {
		t.Fatalf("ignore modified: %q, err = %v", kept, rerr)
	}
}

func negationFixture(t *testing.T, line string) (Layout, string) {
	t.Helper()
	layout := NewLayout(t.TempDir())
	if err := os.MkdirAll(layout.VerdictDir(), 0o755); err != nil {
		t.Fatalf("mkdir verdict dir: %v", err)
	}
	before := "/state/\n" + line + "\n"
	if err := os.WriteFile(layout.GitignoreFile(), []byte(before), 0o644); err != nil {
		t.Fatalf("write ignore: %v", err)
	}
	return layout, before
}

func TestEnsureStateIgnorePreservesBenignNegations(t *testing.T) {
	root := t.TempDir()
	layout := NewLayout(root)
	if err := os.MkdirAll(layout.VerdictDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	before := "# operator notes\n*.log\n!keep.log\n!*.json\n"
	if err := os.WriteFile(layout.GitignoreFile(), []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := layout.EnsureStateIgnore(); err != nil {
		t.Fatalf("EnsureStateIgnore: %v", err)
	}
	kept, err := os.ReadFile(layout.GitignoreFile())
	if err != nil || string(kept) != before+"/state/\n/backtest/\n/index/\nincidents.jsonl.lock\nkb.jsonl.lock\n" {
		t.Fatalf("ignore = %q, err = %v", kept, err)
	}
}

func checkIgnored(t *testing.T, path string) bool {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal("git is required: the ignore contract proves through real git check-ignore")
	}
	cmd := exec.CommandContext(t.Context(), "git", "check-ignore", "-q", path)
	cmd.Env = testenv.Base(nil)
	return cmd.Run() == nil
}

func TestEnsureStateGeneratedFilesStayIgnored(t *testing.T) {
	t.Chdir(t.TempDir())
	gitRun(t, "init", "-q")
	layout := NewLayout(".")
	if err := layout.EnsureStateIgnore(); err != nil {
		t.Fatalf("EnsureStateIgnore: %v", err)
	}
	if err := layout.EnsureStateDir(); err != nil {
		t.Fatalf("EnsureStateDir: %v", err)
	}
	if err := os.WriteFile(layout.GitignoreFile(), []byte("# notes\n*.log\n!keep.log\n!*.json\n/state/\n/backtest/\n/index/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(layout.ConfigFile(), []byte("{\"schema_version\":\"1\"}"), 0o644); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(layout.StateDir(), "evidence.json")
	if err := os.WriteFile(stateFile, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	assertIgnored(t, stateFile, "generated state file")
	assertIgnored(t, filepath.Join(layout.StateDir(), ".gitignore"), "state ignore layer")
	artifact := filepath.Join(layout.Root, ".verdict", "backtest", "run", "mine.json")
	if err := os.MkdirAll(filepath.Dir(artifact), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(artifact, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	assertIgnored(t, artifact, "backtest artifact")
	assertTrackable(t, layout.ConfigFile(), "shared configuration")
}

func assertIgnored(t *testing.T, path, what string) {
	t.Helper()
	if !checkIgnored(t, path) {
		t.Fatalf("git does not ignore the %s %s", what, path)
	}
}

func assertTrackable(t *testing.T, path, what string) {
	t.Helper()
	if checkIgnored(t, path) {
		t.Fatalf("git ignores the %s %s", what, path)
	}
}

func TestParseCreatesNoState(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	if _, ref := Parse([]byte(`{"schema_version":"1"}`)); ref != nil {
		t.Fatalf("Parse: %v", ref)
	}
	if _, err := os.Lstat(filepath.Join(root, VerdictDir)); !os.IsNotExist(err) {
		t.Fatalf(".verdict created by a read: err = %v", err)
	}
}
