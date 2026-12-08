package hostsandbox

import (
	"encoding/binary"
	"errors"
	"os"
	"syscall"
)

// The extended attributes Linux keeps an access list in.
const (
	posixACL = "system.posix_acl_access"
	nfsACL   = "system.nfs4_acl"
	// maxACL is the largest value an extended attribute holds.
	maxACL = 1 << 16
)

// The layout of a POSIX access list: a version word, then entries of a tag, the
// permissions and an id.
const (
	posixVersion   = 2
	posixHeader    = 4
	posixEntry     = 8
	posixPerm      = 2
	posixID        = 4
	posixWrite     = 2
	posixUser      = 0x02
	posixGroupObj  = 0x04
	posixGroup     = 0x08
	posixMask      = 0x10
	posixFullPerms = 7
)

// An NFSv4 access list: a count, then entries of a type, flags, an access mask
// and a principal's name, padded to a word.
const (
	nfsWord  = 4
	nfsWords = 4
	nfsAllow = 0
	// nfsWrites are write, append, delete-child, delete, write-acl and
	// write-owner.
	nfsWrites = 0x2 | 0x4 | 0x40 | 0x10000 | 0x40000 | 0x80000
)

// aclLetsOthersWrite reports an access list on path that lets someone besides
// you, root and its owner write it. One that cannot be read counts.
func aclLetsOthersWrite(path string, gid uint32, private func(gid uint32) bool) bool {
	data, err := attribute(path, posixACL)
	switch {
	case err == nil:
		return posixGrants(data, uint32(os.Getuid()), gid, private) //nolint:gosec // G115: a user id fits
	case errors.Is(err, syscall.ENODATA):
		return false
	case !errors.Is(err, syscall.EOPNOTSUPP):
		return true
	}
	// A filesystem without POSIX lists may keep NFSv4 ones.
	data, err = attribute(path, nfsACL)
	switch {
	case err == nil:
		return nfsGrants(data, gid, private)
	case errors.Is(err, syscall.ENODATA) || errors.Is(err, syscall.EOPNOTSUPP):
		return false
	}
	return true
}

func attribute(path, name string) ([]byte, error) {
	data := make([]byte, maxACL)
	n, err := syscall.Getxattr(path, name, data)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller reads the errno
	}
	return data[:n], nil
}

// posixGrants reports a named user or group, or the owning group, that may
// write: an entry's permissions are what its mask leaves of them. The owner and
// everybody else are in the mode, which is read already.
func posixGrants(data []byte, you, gid uint32, private func(gid uint32) bool) bool {
	if len(data) < posixHeader || (len(data)-posixHeader)%posixEntry != 0 ||
		binary.LittleEndian.Uint32(data) != posixVersion {
		return true
	}
	mask := posixMaskOf(data)
	for at := posixHeader; at < len(data); at += posixEntry {
		if binary.LittleEndian.Uint16(data[at+posixPerm:])&mask&posixWrite == 0 {
			continue
		}
		tag, id := binary.LittleEndian.Uint16(data[at:]), binary.LittleEndian.Uint32(data[at+posixID:])
		if posixOutsider(tag, id, you, gid, private) {
			return true
		}
	}
	return false
}

// posixMaskOf is what a list's mask leaves of an entry's permissions: all of
// them when it has none.
func posixMaskOf(data []byte) uint16 {
	for at := posixHeader; at < len(data); at += posixEntry {
		if binary.LittleEndian.Uint16(data[at:]) == posixMask {
			return binary.LittleEndian.Uint16(data[at+posixPerm:])
		}
	}
	return posixFullPerms
}

// posixOutsider reports an entry for someone besides you and root.
func posixOutsider(tag uint16, id, you, gid uint32, private func(gid uint32) bool) bool {
	switch tag {
	case posixUser:
		return id != you && id != 0
	case posixGroup:
		return !private(id)
	case posixGroupObj:
		return !private(gid)
	}
	return false
}

// nfsGrants reports an entry that lets a principal write who is not the owner
// or your private group. A named principal cannot be told apart from another
// user, so it counts.
func nfsGrants(data []byte, gid uint32, private func(gid uint32) bool) bool {
	count, rest, ok := nfsNumber(data)
	for ; ok && count > 0; count-- {
		var entry nfsACE
		if entry, rest, ok = nfsEntry(rest); ok && entry.letsOutsiderWrite(gid, private) {
			return true
		}
	}
	return !ok
}

// nfsACE is one entry of an NFSv4 access list.
type nfsACE struct {
	who          string
	kind, access uint32
}

func (e nfsACE) letsOutsiderWrite(gid uint32, private func(gid uint32) bool) bool {
	if e.kind != nfsAllow || e.access&nfsWrites == 0 {
		return false
	}
	return e.who != "OWNER@" && (e.who != "GROUP@" || !private(gid))
}

func nfsNumber(data []byte) (n uint32, rest []byte, ok bool) {
	if len(data) < nfsWord {
		return 0, nil, false
	}
	return binary.BigEndian.Uint32(data), data[nfsWord:], true
}

func nfsEntry(data []byte) (entry nfsACE, rest []byte, ok bool) {
	var words [nfsWords]uint32 // type, flags, access mask, the name's length
	rest = data
	for i := range words {
		if words[i], rest, ok = nfsNumber(rest); !ok {
			return nfsACE{}, nil, false
		}
	}
	length := int(words[nfsWords-1])
	padded := (length + nfsWord - 1) / nfsWord * nfsWord
	if padded > len(rest) {
		return nfsACE{}, nil, false
	}
	return nfsACE{kind: words[0], access: words[2], who: string(rest[:length])}, rest[padded:], true
}
