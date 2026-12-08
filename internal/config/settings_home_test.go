package config

import (
	"path/filepath"
	"runtime"
	"testing"
)

// A relative HOME resolves where verdict runs, so a checkout's own file would
// read as the operator's, agents and sandbox allowances with it.
func TestSettingsPathNeedsAnAbsoluteHome(t *testing.T) {
	t.Parallel()
	moved := t.TempDir()
	for _, home := range []string{"", ".", "rel", "../x", "~"} {
		if got := SettingsPath(home, ""); got != "" {
			t.Errorf("SettingsPath(%q) = %q, want no path", home, got)
		}
		if got := RegistryPath(home, ""); got != "" {
			t.Errorf("RegistryPath(%q) = %q, want no path", home, got)
		}
		if got, want := SettingsPath(home, moved), filepath.Join(moved, "verdict", "settings.json"); got != want {
			t.Errorf("SettingsPath(%q, absolute XDG_CONFIG_HOME) = %q, want %q", home, got, want)
		}
	}
}

// A unix-spelled home names a fixed directory only where `/` is the root: on
// Windows it is relative to the current drive, and the reverse for `C:\`.
func TestSettingsPathReadsTheHostsOwnSpelling(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"/c/Users/dev": "/c/Users/dev/.config/verdict/settings.json",
		`C:\Users\dev`: "",
	}
	if runtime.GOOS == "windows" {
		want = map[string]string{
			"/c/Users/dev": "",
			`C:\Users\dev`: `C:\Users\dev\.config\verdict\settings.json`,
		}
	}
	for home, path := range want {
		if got := SettingsPath(home, ""); got != path {
			t.Errorf("SettingsPath(%q) = %q, want %q", home, got, path)
		}
	}
}

func TestNoSettingsPathReadsNoSettings(t *testing.T) {
	t.Chdir(t.TempDir())
	got, ref := LoadPersonal("")
	if ref != nil || len(got.Agents) != 0 {
		t.Fatalf("LoadPersonal(\"\") = %+v, %v; want empty settings", got, ref)
	}
}
