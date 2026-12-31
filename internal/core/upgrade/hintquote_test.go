package upgrade

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUninstallCommandQuotesPaths(t *testing.T) {
	t.Parallel()
	t.Run("project root with a space", func(t *testing.T) {
		t.Parallel()
		root := spacedProject(t)
		exe := filepath.Join(root, "node_modules", "verdict", "bin", "verdict")
		got := ownerRemoves(&detection{Channel: ChannelProject, goos: "linux", exe: exe})
		want := "remove it with: cd '" + root + "' && npm uninstall @stainless-code/verdict"
		if got != want {
			t.Errorf("ownerRemoves = %q, want %q", got, want)
		}
	})
	t.Run("skills dir with a space", func(t *testing.T) {
		t.Parallel()
		home := filepath.Join(t.TempDir(), "home dir")
		exe := filepath.Join(home, ".agents", "skills", "verdict", "bin", "verdict")
		got, ok := skillUninstallCommand("linux", exe)
		if !ok {
			t.Fatalf("skillUninstallCommand(%q) = false, want the skill command", exe)
		}
		want := "verdict skill uninstall --dir '" + filepath.Join(home, ".agents", "skills") + "' --force"
		if got != want {
			t.Errorf("skillUninstallCommand = %q, want %q", got, want)
		}
	})
}

func spacedProject(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "my project")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"dependencies":{"@stainless-code/verdict":"^1.0.0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestSkillUninstallCommandOwnsTheSkillDecision(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	verdictExe := filepath.Join(home, ".agents", "skills", "verdict", "bin", "verdict")
	cmd, ok := skillUninstallCommand("linux", verdictExe)
	if !ok {
		t.Fatalf("skillUninstallCommand(%q) = false, want the skill command", verdictExe)
	}
	if !strings.HasPrefix(cmd, "verdict skill uninstall --dir ") || !strings.HasSuffix(cmd, " --force") {
		t.Errorf("skillUninstallCommand = %q, want the skill uninstall command", cmd)
	}
	siblingExe := filepath.Join(home, ".agents", "skills", "other", "bin", "verdict")
	if cmd, ok := skillUninstallCommand("linux", siblingExe); ok || cmd != "" {
		t.Errorf("skillUninstallCommand(%q) = %q, %v, want no command for a sibling root", siblingExe, cmd, ok)
	}
}
