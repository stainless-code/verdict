package serve

import (
	"os"
	"testing"
	"time"
)

func TestARelativeHomeKeepsNoRegistry(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", "rel")
	t.Setenv("USERPROFILE", "rel")
	t.Setenv("XDG_CONFIG_HOME", "")
	if _, err := discoveryLayer(dir, time.Now, Request{}, &serveOptions{}, verbServe); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("working directory = %v (%v), want it untouched", entries, err)
	}
}
