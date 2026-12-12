//go:build unix

package storelock

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"
)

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
