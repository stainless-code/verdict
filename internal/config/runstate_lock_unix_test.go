//go:build unix

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestALinkedRunStateLockNamesItself proves the run-state lock's wrapper keeps
// the lock's reason and remedy in its own message.
func TestALinkedRunStateLockNamesItself(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), VerdictDir, StateDirName, "7")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("never", filepath.Join(dir, runStateFileName+".lock")); err != nil {
		t.Fatal(err)
	}
	_, err := AppendTrigger(dir, &TriggerDecision{})
	if err == nil || !strings.Contains(err.Error(), "a symlink") || !strings.Contains(err.Error(), "remove it") {
		t.Fatalf("err = %v; want the lock's reason and remedy", err)
	}
}
