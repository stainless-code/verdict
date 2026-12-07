//go:build unix

package run

import (
	"io/fs"
	"os"
	"syscall"
)

// ownedByAnotherUser reports a file neither you nor root owns.
func ownedByAnotherUser(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid != 0 && int(stat.Uid) != os.Getuid()
}
