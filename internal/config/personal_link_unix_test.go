//go:build unix

package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestSettingsLinkedToNothingAreNoUnsetCeiling proves a broken link where the
// spend ceilings live refuses instead of reading as an operator with none.
func TestSettingsLinkedToNothingAreNoUnsetCeiling(t *testing.T) {
	t.Parallel()
	for name, linked := range map[string]string{"file": "verdict/settings.json", "directory": "verdict"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			refusesDanglingSettings(t, linked)
		})
	}
}

func refusesDanglingSettings(t *testing.T, linked string) {
	t.Helper()
	base := t.TempDir()
	at := filepath.Join(base, linked)
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "gone"), at); err != nil {
		t.Fatal(err)
	}
	got, ref := LoadPersonal(filepath.Join(base, "verdict", "settings.json"))
	if ref == nil || ref.Code != CodeBadConfig {
		t.Fatalf("LoadPersonal = %+v, %v, want bad-config", got, ref)
	}
}

func TestNoSettingsFileSetsNoCeiling(t *testing.T) {
	t.Parallel()
	if _, ref := LoadPersonal(filepath.Join(t.TempDir(), "verdict", "settings.json")); ref != nil {
		t.Fatalf("no settings file = %v, want none set", ref)
	}
}
