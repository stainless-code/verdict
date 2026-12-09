//go:build unix

package storelock

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"
)

// TestReleaseFreesTheLockWhileACopyOfTheDescriptorIsOpen proves a released
// lock is free at once, even while another descriptor on the same open file
// stays open. A fork that is mid-exec in this process holds exactly that: the
// child's copy of the lock descriptor, which a Close alone leaves claiming the
// lock until the child execs. The copy here is a dup, the same open file the
// child would share, held for the whole test so no timing decides it.
func TestReleaseFreesTheLockWhileACopyOfTheDescriptorIsOpen(t *testing.T) {
	t.Parallel()
	store := filepath.Join(t.TempDir(), "kb.jsonl")
	lk, err := acquire(store, 0, func() error { return nil })
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	child, err := syscall.Dup(int(lk.f.Fd()))
	if err != nil {
		t.Fatalf("dup: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Close(child) })
	lk.release()
	next, err := Acquire(store, 0)
	if errors.Is(err, ErrBusy) {
		t.Fatal("Acquire right after a release = ErrBusy, want the lock free while a copy of the descriptor is open")
	}
	if err != nil {
		t.Fatalf("Acquire after the release: %v", err)
	}
	next()
}
