package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The checkout's own settings file is not JSON, so a verb that reads it says
// so. Every verb that takes a settings path is here, plus the MCP transport.
func TestARelativeHomeReadsNoSettingsFromTheWorkingDirectory(t *testing.T) {
	for _, home := range []string{"", ".", "rel"} {
		for _, argv := range [][]string{
			{"config", "o/r", "mine"},
			{"pack", "list"},
			{"extension", "test", "planted"},
			{"fetch", "o/r", "1"},
			{"fetch-local", "o/r", "mine", "--worktree"},
			{"loop", "o/r", "mine", "--print"},
			{"backtest", "fixtures"},
			{"demo"},
			{"mcp"},
		} {
			t.Run("HOME="+home+" "+argv[0], func(t *testing.T) {
				leavesCheckoutSettingsUnread(t, home, argv)
			})
		}
	}
}

func leavesCheckoutSettingsUnread(t *testing.T, home string, argv []string) {
	t.Helper()
	hermeticEnv(t)
	t.Chdir(t.TempDir())
	for _, at := range []string{".config", "rel/.config"} {
		plant(t, filepath.Join(at, "verdict", "settings.json"), "{")
	}
	// No git, gh or agent to reach.
	t.Setenv("PATH", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("HOME", home)
	_, out, errOut := runCapture(t, argv)
	for _, read := range []string{"bad-settings", "bad-config", "is not valid JSON"} {
		if strings.Contains(out+errOut, read) {
			t.Errorf("the checkout's settings were read:\n%s%s", out, errOut)
		}
	}
}

func plant(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A HOME that names no settings file drops the operator's limits too, so it
// is never silent.
func TestAHomeThatNamesNoSettingsWarns(t *testing.T) {
	const dropped = "so no personal settings are read, spend limits and privacy exclusions included: " +
		"set HOME to your home directory\n"
	for home, want := range map[string]string{
		"rel": `warn: HOME "rel" is not an absolute path, ` + dropped,
		"":    "warn: HOME is unset, " + dropped,
	} {
		t.Run("HOME="+home, func(t *testing.T) {
			hermeticEnv(t)
			t.Chdir(t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("USERPROFILE", "")
			t.Setenv("HOME", home)
			_, _, errOut := runCapture(t, []string{"pack", "list"})
			if !strings.Contains(errOut, want) {
				t.Errorf("stderr = %q, want %q", errOut, want)
			}
		})
	}
}

// Windows shells set USERPROFILE, not HOME; elsewhere an unset HOME is no home.
func TestEnvMapHomeWhenUnset(t *testing.T) {
	got := envMap(func(k string) string {
		if k == "USERPROFILE" {
			return `C:\Users\dev`
		}
		return ""
	})
	want := ""
	if runtime.GOOS == "windows" {
		want = `C:\Users\dev`
	}
	if got["HOME"] != want {
		t.Errorf("HOME = %q, want %q", got["HOME"], want)
	}
}
