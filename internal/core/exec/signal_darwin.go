package exec

import (
	"encoding/binary"
	"math"
	"runtime"
	"syscall"
	"unsafe"
)

// macOS gives no handle on a process that is not a child; the kernel signals
// one incarnation of a process number only.
const (
	// proc_pidinfo's PROC_PIDUNIQIDENTIFIERINFO, whose version is the word at
	// versionAt.
	uniqueInfo     = 17
	uniqueInfoSize = 56
	versionAt      = 32

	tokenWords   = 8
	tokenPID     = 5
	tokenVersion = 7

	signalAttempts = 100
)

//go:cgo_import_dynamic libc_proc_pidinfo proc_pidinfo "/usr/lib/libSystem.B.dylib"
//go:cgo_import_dynamic libc_proc_listpids proc_listpids "/usr/lib/libSystem.B.dylib"
//go:cgo_import_dynamic libc_proc_signal_with_audittoken proc_signal_with_audittoken "/usr/lib/libSystem.B.dylib"

var procPidinfoAddr, procListpidsAddr, procSignalAddr uintptr

func incarnation(pid int) (uint32, bool) {
	var info [uniqueInfoSize]byte
	if !pidInfo(pid, uniqueInfo, info[:]) {
		return 0, false
	}
	return binary.LittleEndian.Uint32(info[versionAt:]), true
}

func pidInfo(pid int, flavor uintptr, into []byte) bool {
	n, _, errno := libSystemCall(procPidinfoAddr, uintptr(pid), flavor, 0,
		uintptr(unsafe.Pointer(&into[0])), uintptr(len(into)), 0)
	return errno == 0 && n&math.MaxUint32 == uintptr(len(into))
}

func signalIncarnation(pid int, version uint32, sig syscall.Signal) bool {
	token := [tokenWords]uint32{tokenPID: uint32(pid), tokenVersion: version} //nolint:gosec // G115: a pid is a C int
	// The call returns the errno itself, 0 for a signal that was sent.
	at := uintptr(unsafe.Pointer(&token[0]))
	result, _, _ := libSystemCall(procSignalAddr, at, uintptr(sig), 0, 0, 0, 0) //nolint:errcheck // as above
	runtime.KeepAlive(&token)
	return result&math.MaxUint32 == 0
}

func signalIf(pid int, sig syscall.Signal, own func() bool) bool {
	for range signalAttempts {
		version, found := incarnation(pid)
		if !found || !own() {
			return false
		}
		if signalIncarnation(pid, version, sig) {
			return true
		}
	}
	return false
}
