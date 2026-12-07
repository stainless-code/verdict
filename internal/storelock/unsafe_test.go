package storelock_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/storelock"
)

const otherBytes = "somebody else's file\n"

// refusesLock asserts both entry points refuse the store's planted lock, naming
// why and the remedy, and hand back no release.
func refusesLock(t *testing.T, store, why string) {
	t.Helper()
	release, err := storelock.Acquire(store, storelock.DefaultWait)
	assertUnsafe(t, release, err, why)
	release, err = storelock.AcquireContext(context.Background(), store, storelock.DefaultWait)
	assertUnsafe(t, release, err, why)
}

func assertUnsafe(t *testing.T, release func(), err error, why string) {
	t.Helper()
	if release != nil {
		release()
		t.Fatal("an unsafe lock was taken")
	}
	if !errors.Is(err, storelock.ErrUnsafe) {
		t.Fatalf("err = %v; want ErrUnsafe", err)
	}
	if msg := err.Error(); !strings.Contains(msg, "("+why+")") || !strings.Contains(msg, "remove it") {
		t.Fatalf("err = %q; want %q and the remedy", msg, why)
	}
}

// plantOther writes the file a link would reach.
func plantOther(t *testing.T) (store, other string) {
	t.Helper()
	dir := t.TempDir()
	other = filepath.Join(dir, "other")
	if err := os.WriteFile(other, []byte(otherBytes), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "budget.json"), other
}

func symlinkLock(t *testing.T, target, store string) {
	t.Helper()
	if err := os.Symlink(target, storelock.LockPath(store)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

func assertUntouched(t *testing.T, other string) {
	t.Helper()
	raw, err := os.ReadFile(other)
	if err != nil || string(raw) != otherBytes {
		t.Fatalf("linked file = %q, %v; want it untouched", raw, err)
	}
}

func TestAcquireRefusesALinkedLock(t *testing.T) {
	t.Parallel()
	store, other := plantOther(t)
	symlinkLock(t, other, store)
	refusesLock(t, store, "a symlink")
	assertUntouched(t, other)
}

func TestAcquireCreatesNothingThroughADanglingLock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store, target := filepath.Join(dir, "budget.json"), filepath.Join(dir, "never")
	symlinkLock(t, target, store)
	refusesLock(t, store, "a symlink")
	if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the link's target was created: %v", err)
	}
}

func TestAcquireRefusesAHardLinkedLock(t *testing.T) {
	t.Parallel()
	store, other := plantOther(t)
	if err := os.Link(other, storelock.LockPath(store)); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	refusesLock(t, store, "hard-linked")
	assertUntouched(t, other)
}

func TestAcquireRefusesADirectoryLock(t *testing.T) {
	t.Parallel()
	store := filepath.Join(t.TempDir(), "budget.json")
	if err := os.Mkdir(storelock.LockPath(store), 0o700); err != nil {
		t.Fatal(err)
	}
	refusesLock(t, store, "not a regular file")
}
