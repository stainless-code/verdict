// Package storelock is the OS advisory lock that keeps one store's
// read-modify-write to one writer at a time: flock on Unix, LockFileEx on
// Windows. The lock is only ever a plain file with one name: a lock path sits
// in a directory other processes can write, so it is never followed, and
// nothing is created through it, nor through a linked store directory above it
// ([storepath]).
package storelock

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	// LockSuffix names the file beside the store that carries the lock. It
	// outlives every write: a waiter already holds a descriptor on it, and
	// unlinking would let the next claimant lock a fresh file beside the one
	// the waiter is polling.
	LockSuffix = ".lock"
	// lockMode is the lock file's owner-only mode. It carries no state of its
	// own: the kernel holds the lock, not the bytes.
	lockMode = 0o600
	// DefaultWait bounds the wait for a concurrent write: longer than any
	// store write takes, shorter than an operator's patience.
	DefaultWait = 5 * time.Second
	// pollInterval is the retry interval while another writer holds the lock.
	pollInterval = 5 * time.Millisecond
)

// ErrBusy marks a store whose lock could not be taken inside the wait window.
// The holder is still running, so the caller may retry.
var ErrBusy = errors.New("store lock busy")

// ErrUnsafe marks a lock path that is not a plain file of its own. Its message
// names the remedy, so a caller adds none.
var ErrUnsafe = errors.New("is not a plain lock file")

// Why a lock path is refused.
const (
	whySymlink    = "a symlink"
	whyNotRegular = "not a regular file"
)

// LockPath names the lock file beside the store at path.
func LockPath(store string) string { return store + LockSuffix }

// Acquire takes the exclusive lock guarding store, waiting up to wait for the
// holder to finish. The kernel owns it: it is released when the holding
// process exits, however it exits, so a crashed writer leaves no stale lock to
// break and a paused one keeps the bytes it is writing.
func Acquire(store string, wait time.Duration) (func(), error) {
	lk, err := acquire(store, wait, func() error {
		time.Sleep(pollInterval)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return lk.release, nil
}

// AcquireContext takes the same lock and stops waiting when ctx is canceled.
func AcquireContext(ctx context.Context, store string, wait time.Duration) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lk, err := acquire(store, wait, func() error {
		select {
		case <-ctx.Done():
		case <-time.After(pollInterval):
		}
		return ctx.Err()
	})
	if err != nil {
		return nil, err
	}
	return lk.release, nil
}

// held is a lock this process owns: the descriptor the kernel's claim sits on.
type held struct{ f *os.File }

func acquire(store string, wait time.Duration, pause func() error) (*held, error) {
	if err := storepath.Check(LockPath(store)); err != nil {
		return nil, fmt.Errorf("store lock %s: %w", LockPath(store), err) //nolint:wrapcheck // the file names the lock
	}
	f, err := openLock(LockPath(store))
	if err != nil {
		return nil, err
	}
	if err := awaitLock(f, time.Now().Add(wait), pause); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &held{f: f}, nil
}

// release gives the lock up before the descriptor goes: closing alone leaves
// it held for as long as another process keeps a copy of the descriptor, and a
// concurrent fork in this process hands one to its child until that child
// execs. A writer waiting on the lock would then read the store as busy while
// no writer holds it.
func (h *held) release() {
	unlock(h.f)
	_ = h.f.Close()
}

// openLock opens the lock file, creating it when there is none. openFlags keeps
// the open from following a link, and [unsafeFile] answers for the descriptor
// that would be locked, so a name swapped under the open cannot answer for it.
func openLock(file string) (*os.File, error) {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR|openFlags, lockMode)
	if err != nil {
		if why := unsafeName(file); why != "" {
			return nil, unsafeLock(file, why)
		}
		return nil, fmt.Errorf("store lock %s: %w", file, err) //nolint:wrapcheck // the file names the lock
	}
	if why := unsafeFile(f); why != "" {
		_ = f.Close()
		return nil, unsafeLock(file, why)
	}
	return f, nil
}

// unsafeName says why the open of file refused what is there, "" when it failed
// for another reason.
func unsafeName(file string) string {
	info, err := os.Lstat(file)
	switch {
	case err != nil:
		return ""
	case info.Mode()&fs.ModeSymlink != 0:
		return whySymlink
	case !info.Mode().IsRegular():
		return whyNotRegular
	}
	return ""
}

func unsafeLock(file, why string) error {
	//nolint:wrapcheck // the package's own sentinel
	return fmt.Errorf("store lock %s %w (%s): remove it while no other run is writing, then re-run",
		file, ErrUnsafe, why)
}

// awaitLock polls the kernel for the lock until deadline, refusing [ErrBusy]
// while another writer holds it.
func awaitLock(f *os.File, deadline time.Time, pause func() error) error {
	var waitErr error
	for ; waitErr == nil; waitErr = pause() {
		held, err := tryLock(f)
		if held || err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return ErrBusy //nolint:wrapcheck // the package's own sentinel
		}
	}
	return waitErr
}
