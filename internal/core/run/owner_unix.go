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

// The write bits of a mode's group and other triads.
const (
	groupWrite fs.FileMode = 0o020
	otherWrite fs.FileMode = 0o002
)

// writableByOthers reports a directory someone besides you and root can add to:
// another user's, a world-writable one, or one writable by a group that is not
// your primary group. A sticky bit changes none of that: it stops others
// removing your entries, not making their own.
func writableByOthers(info fs.FileInfo) bool {
	perm := info.Mode().Perm()
	if ownedByAnotherUser(info) || perm&otherWrite != 0 {
		return true
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return perm&groupWrite != 0 && (!ok || int(stat.Gid) != os.Getgid())
}
