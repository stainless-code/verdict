//go:build windows

package pack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckOrgEntryAllowsAnotherVolume(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	other := secondVolume(t, filepath.VolumeName(root))
	listed := filepath.Join(other+`\`, "packs", "team")
	if ref := CheckOrgEntry(root, listed); ref != nil {
		t.Fatalf("%s = %s: %s, want no refusal", listed, ref.Code, ref.Message)
	}
}

func secondVolume(t *testing.T, vol string) string {
	t.Helper()
	for letter := 'D'; letter <= 'Z'; letter++ {
		candidate := string(letter) + ":"
		if strings.EqualFold(candidate, vol) {
			continue
		}
		if info, err := os.Stat(candidate + `\`); err == nil && info.IsDir() {
			return candidate
		}
	}
	t.Skip("this host has a single volume; a cross-volume Rel error needs two")
	return ""
}
