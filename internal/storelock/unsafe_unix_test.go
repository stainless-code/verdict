//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package storelock_test

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stainless-code/verdict/internal/storelock"
)

func TestAcquireRefusesAFIFOLock(t *testing.T) {
	t.Parallel()
	store := filepath.Join(t.TempDir(), "budget.json")
	if err := syscall.Mkfifo(storelock.LockPath(store), 0o600); err != nil {
		t.Fatal(err)
	}
	refusesLock(t, store, "not a regular file")
}
