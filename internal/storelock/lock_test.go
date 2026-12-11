package storelock_test

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/storelock"
)

func TestAcquireRefusesAHeldStore(t *testing.T) {
	store := filepath.Join(t.TempDir(), "kb.jsonl")
	unlock, err := storelock.Acquire(store, storelock.DefaultWait)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	release, err := storelock.Acquire(store, 20*time.Millisecond)
	if !errors.Is(err, storelock.ErrBusy) {
		t.Fatalf("Acquire under a holder = %v; want ErrBusy", err)
	}
	if release != nil {
		t.Fatal("a refused Acquire returned a release")
	}
	unlock()
	release, err = storelock.Acquire(store, storelock.DefaultWait)
	if err != nil {
		t.Fatalf("Acquire after the holder released: %v", err)
	}
	release()
}

func TestLockPathSitsBesideTheStore(t *testing.T) {
	if got, want := storelock.LockPath(".verdict/kb.jsonl"), ".verdict/kb.jsonl.lock"; got != want {
		t.Errorf("LockPath = %q; want %q", got, want)
	}
}
