//go:build unix

package hostsandbox

import (
	"io/fs"
	"os"
	"syscall"
)

func inode(info fs.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return st.Ino
	}
	return 0
}

func owned(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}

func writable(dir string, info fs.FileInfo) bool {
	const writeOK = 2
	return syscall.Access(dir, writeOK) == nil || owned(info)
}

func hardLinked(info fs.FileInfo) bool { return names(info) > 1 }

// names counts the names that a file has, none for a deleted one.
func names(info fs.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Nlink) // narrower on other systems
	}
	return 0
}
