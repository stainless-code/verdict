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
		return widened(st.Nlink)
	}
	return 0
}

// widened takes any width that Stat_t.Nlink has. Where it is a uint64 already,
// a plain conversion is one too many for the linter, and an exception for it is
// one too many elsewhere.
func widened[T uint16 | uint32 | uint64](n T) uint64 { return uint64(n) }
