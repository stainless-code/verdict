package hostsandbox

import (
	"encoding/binary"
	"errors"
	"os"
	"runtime"
	"slices"
	"syscall"
	"unsafe"
)

// libSystemCall is the syscall package's own way into libSystem without cgo.
// The symbol it takes is the address of a trampoline in acl_darwin_$GOARCH.s.
//
//go:linkname libSystemCall syscall.syscall6
func libSystemCall(fn, a1, a2, a3, a4, a5, a6 uintptr) (r1, r2 uintptr, err syscall.Errno)

//go:cgo_import_dynamic libc_getattrlist getattrlist "/usr/lib/libSystem.B.dylib"
//go:cgo_import_dynamic libc_mbr_uid_to_uuid mbr_uid_to_uuid "/usr/lib/libSystem.B.dylib"

// The trampolines in acl_darwin_$GOARCH.s.
var getattrlistAddr, uidToUUIDAddr uintptr

// attrList asks getattrlist(2) for one common attribute, the access list.
type attrList struct {
	count, reserved                       uint16
	common, volume, directory, file, fork uint32
}

const (
	attrBitmaps          = 5
	attrExtendedSecurity = 0x00400000
	// securityBytes holds the largest access list the kernel keeps.
	securityBytes = 1 << 14
)

// The layout of the answer: its length, a reference to the data by offset and
// length, then a magic number, two ids, an entry count, flags and the entries,
// each an id, flags and rights.
const (
	referenceAt   = 4
	referenceSize = 8
	lengthAt      = 4
	securityMagic = 0x012cc16d
	countAt       = 36
	entriesAt     = 44
	entrySize     = 24
	entryFlags    = 16
	entryRights   = 20
	noAccessList  = 0xFFFFFFFF
	kindMask      = 0xf
	kindPermit    = 1
	// writeRights are write or add a file, delete, append or add a directory,
	// delete a child, write the security, take ownership, and the generic all
	// and write.
	writeRights = 1<<2 | 1<<4 | 1<<5 | 1<<6 | 1<<12 | 1<<13 | 1<<21 | 1<<23
)

// userID is how an access list names a user.
type userID [16]byte

// aclLetsOthersWrite reports an access list on path that lets someone besides
// you and root write it, or add to it an entry they can write. One that cannot
// be read counts.
func aclLetsOthersWrite(path string, _ uint32, _ func(gid uint32) bool) bool {
	data, err := securityOf(path)
	if err != nil {
		// A filesystem without access lists grants nothing through one.
		return !errors.Is(err, syscall.ENOTSUP)
	}
	var trusted []userID
	for _, uid := range []int{os.Getuid(), 0} {
		id, ok := userIDOf(uid)
		if !ok {
			return true
		}
		trusted = append(trusted, id)
	}
	return securityGrants(data, trusted)
}

// securityOf is path's security record, empty when it has none.
func securityOf(path string) ([]byte, error) {
	name, err := syscall.BytePtrFromString(path)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller reads the errno
	}
	want := attrList{count: attrBitmaps, common: attrExtendedSecurity}
	buf := make([]byte, securityBytes)
	_, _, errno := libSystemCall(getattrlistAddr, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&want)),
		uintptr(unsafe.Pointer(&buf[0])), securityBytes, 0, 0)
	runtime.KeepAlive(name)
	runtime.KeepAlive(&want)
	if errno != 0 {
		return nil, errno
	}
	total := int(binary.LittleEndian.Uint32(buf))
	if total < referenceAt+referenceSize || total > len(buf) {
		return nil, syscall.EOVERFLOW
	}
	offset := int(int32(binary.LittleEndian.Uint32(buf[referenceAt:]))) //nolint:gosec // G115: a signed offset
	length := int(binary.LittleEndian.Uint32(buf[referenceAt+lengthAt:]))
	start := referenceAt + offset
	if length == 0 {
		return nil, nil
	}
	if start < referenceAt+referenceSize || length < 0 || start+length > total {
		return nil, syscall.EOVERFLOW
	}
	return buf[start : start+length], nil
}

func userIDOf(uid int) (userID, bool) {
	var id userID
	result, _, _ := libSystemCall(uidToUUIDAddr, uintptr(uid), uintptr(unsafe.Pointer(&id[0])), 0, 0, 0, 0) //nolint:errcheck // as below
	runtime.KeepAlive(&id)
	// The call returns the errno itself.
	return id, uint32(result) == 0 //nolint:gosec // G115: a C int
}

// securityGrants reports an entry that lets a user outside trusted write. An
// entry that is only inherited counts too: what is made there gets it.
func securityGrants(data []byte, trusted []userID) bool {
	if len(data) == 0 {
		return false
	}
	if len(data) < entriesAt || binary.LittleEndian.Uint32(data) != securityMagic {
		return true
	}
	count := binary.LittleEndian.Uint32(data[countAt:])
	if count == noAccessList {
		return false
	}
	entries := data[entriesAt:]
	if int(count) > len(entries)/entrySize {
		return true
	}
	return anyLetsOutsiderWrite(entries, int(count), trusted)
}

func anyLetsOutsiderWrite(entries []byte, count int, trusted []userID) bool {
	for i := range count {
		if letsOutsiderWrite(entries[i*entrySize:], trusted) {
			return true
		}
	}
	return false
}

// letsOutsiderWrite reports an entry that permits a user outside trusted to
// write.
func letsOutsiderWrite(entry []byte, trusted []userID) bool {
	permits := binary.LittleEndian.Uint32(entry[entryFlags:])&kindMask == kindPermit
	writes := binary.LittleEndian.Uint32(entry[entryRights:])&writeRights != 0
	return permits && writes && !slices.Contains(trusted, userID(entry[:entryFlags]))
}
