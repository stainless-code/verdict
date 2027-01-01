package hostsandbox

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

//go:cgo_import_dynamic libc_clonefile clonefile "/usr/lib/libSystem.B.dylib"

var clonefileAddr uintptr

// cloneNoFollow refuses a source that is a link.
const cloneNoFollow = 1

// CloneDir makes to a clone of the folder from, with all that is in it: on APFS
// both share their blocks until one of them is written. to must not exist, and
// has to lie on the same volume.
func CloneDir(from, to string) error {
	src, err := syscall.BytePtrFromString(from)
	if err != nil {
		return err //nolint:wrapcheck // the caller copies the files instead
	}
	dst, err := syscall.BytePtrFromString(to)
	if err != nil {
		return err //nolint:wrapcheck // likewise
	}
	_, _, errno := libSystemCall(clonefileAddr, uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(dst)), cloneNoFollow, 0, 0, 0)
	runtime.KeepAlive(src)
	runtime.KeepAlive(dst)
	if errno != 0 {
		return &os.LinkError{Op: "clone", Old: from, New: to, Err: errno}
	}
	return nil
}
