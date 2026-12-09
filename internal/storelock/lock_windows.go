//go:build windows

package storelock

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	// lockfileExclusiveLock and lockfileFailImmediately are the LockFileEx
	// flags: one exclusive, non-blocking claim on the range below.
	lockfileExclusiveLock   = 0x00000002
	lockfileFailImmediately = 0x00000001
	// lockBytes is the length of the range every writer locks. One byte at
	// offset zero locks the file for this protocol.
	lockBytes = 1
	// errLockViolation is ERROR_LOCK_VIOLATION: another handle holds the range.
	errLockViolation syscall.Errno = 33
)

// kernel32 and lockFileEx reach the one Win32 call the syscall package leaves
// out for files. A lazy lookup keeps the module graph at zero dependencies.
var (
	kernel32   = syscall.NewLazyDLL("kernel32.dll")
	lockFileEx = kernel32.NewProc("LockFileEx")
)

// openFlags open a reparse point (symlink, junction) as itself, so the open
// neither follows it nor creates its target; [unsafeFile] then refuses it.
const openFlags = syscall.FILE_FLAG_OPEN_REPARSE_POINT

// unsafeFile says why the opened lock is no plain file of its own, "" when it
// is one. A handle that cannot be inspected is refused.
func unsafeFile(f *os.File) string {
	var data syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &data); err != nil {
		return whyNotRegular
	}
	switch {
	case data.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0:
		return whySymlink
	case data.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0:
		return whyNotRegular
	case data.NumberOfLinks > 1:
		return "hard-linked"
	}
	return ""
}

// tryLock claims the exclusive lock on f without waiting, reporting false while
// another process holds it.
func tryLock(f *os.File) (bool, error) {
	var rangeLock syscall.Overlapped
	held, _, err := lockFileEx.Call(f.Fd(), lockfileExclusiveLock|lockfileFailImmediately,
		0, lockBytes, 0, uintptr(unsafe.Pointer(&rangeLock)))
	if held != 0 {
		return true, nil
	}
	if errors.Is(err, errLockViolation) {
		return false, nil
	}
	return false, fmt.Errorf("store lock %s: %w", f.Name(), err) //nolint:wrapcheck // the file names the lock
}

// unlock has nothing to add on Windows: Go opens the lock file's handle
// non-inheritable, so no child holds a copy and closing the handle releases
// the range.
func unlock(*os.File) {}
