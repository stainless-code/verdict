package hostsandbox

import (
	"os"
	"syscall"
)

// replaceable reports whether this user can rename or recreate an entry of dir,
// now or after making it writable, which its owner can.
func replaceable(dir string) bool {
	const writeOK = 2
	if syscall.Access(dir, writeOK) == nil {
		return true
	}
	info, err := os.Lstat(dir)
	return err == nil && owned(info)
}
