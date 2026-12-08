package journal

import (
	"path/filepath"
	"runtime"
	"testing"
)

// A relative base would keep the journal inside whatever checkout verdict runs
// in, which could then supply one.
func TestStateDirNeedsAbsoluteBases(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for name, env := range map[string]map[string]string{
		"relative HOME":           {"HOME": "rel"},
		"relative XDG_STATE_HOME": {"XDG_STATE_HOME": "rel"},
		"relative Windows homes":  {"LOCALAPPDATA": "rel", "USERPROFILE": "rel"},
	} {
		if got := StateDir(env); got != "" {
			t.Errorf("%s: StateDir = %q, want none", name, got)
		}
	}
	want := filepath.Join(home, ".local", "state")
	if runtime.GOOS == "windows" {
		want = home
	}
	env := map[string]string{"XDG_STATE_HOME": "rel", "HOME": home, "LOCALAPPDATA": home}
	if got := StateDir(env); got != want {
		t.Errorf("StateDir past a relative XDG_STATE_HOME = %q, want %q", got, want)
	}
}
