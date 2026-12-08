package config

import (
	"path/filepath"
	"testing"
)

// TestSettingsPathIgnoresARelativeConfigHome: a relative value resolves where
// verdict runs, so a checkout's own file would read as the operator's.
func TestSettingsPathIgnoresARelativeConfigHome(t *testing.T) {
	t.Parallel()
	home, moved := t.TempDir(), t.TempDir()
	fallback := filepath.Join(home, ".config", "verdict", "settings.json")
	for xdg, want := range map[string]string{
		"":     fallback,
		".":    fallback,
		"cfg":  fallback,
		"../x": fallback,
		moved:  filepath.Join(moved, "verdict", "settings.json"),
	} {
		if got := SettingsPath(home, xdg); got != want {
			t.Errorf("SettingsPath(home, %q) = %q, want %q", xdg, got, want)
		}
	}
}
