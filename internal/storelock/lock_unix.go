//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package storelock

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

const openFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK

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

func unlock(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:errcheck // the Close that follows releases it
}
