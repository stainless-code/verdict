//go:build unix

package hostsandbox

import (
	"io/fs"
	"os"
	"syscall"
)

// inode is info's inode number, which narrows a search [os.SameFile] settles.
func inode(info fs.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return st.Ino
	}
	return 0
}

// owned reports whether this user owns the file info describes.
func owned(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}

// writable reports whether this user can write dir, which info describes, or
// owns it and so can make it writable.
func writable(dir string, info fs.FileInfo) bool {
	const writeOK = 2
	return syscall.Access(dir, writeOK) == nil || owned(info)
}

// hardLinked reports whether the file info describes has more than one name.
func hardLinked(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
}
