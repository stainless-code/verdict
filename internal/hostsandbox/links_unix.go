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

// hardLinked reports whether the file info describes has more than one name.
func hardLinked(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
}
