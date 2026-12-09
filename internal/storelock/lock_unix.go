//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package storelock

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// openFlags refuse a symlink at the lock path, dangling ones included, and keep
// the open of a FIFO from waiting for its other end.
const openFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK

// unsafeFile says why the opened lock is no plain file of its own, "" when it
// is one.
func unsafeFile(f *os.File) string {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return whyNotRegular
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		return "hard-linked"
	}
	return ""
}

// tryLock claims the exclusive lock on f without waiting, reporting false while
// another process holds it. A signal interrupts the syscall before it answers,
// which reads as not held: the poll retries.
func tryLock(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, syscall.EWOULDBLOCK), errors.Is(err, syscall.EINTR):
		return false, nil
	default:
		return false, fmt.Errorf("store lock %s: %w", f.Name(), err) //nolint:wrapcheck // the file names the lock
	}
}

// unlock drops the lock on the open file description itself, so a copy of the
// descriptor in a forked child that has not yet exec'd stops holding it too.
// The error is dropped: the Close that follows releases what an unlock that
// failed leaves, and there is no caller left to act on it.
func unlock(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:errcheck // the Close that follows releases it
}
