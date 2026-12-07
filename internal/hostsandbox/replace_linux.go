package hostsandbox

import "syscall"

// replaceable reports whether this user can rename or recreate an entry of
// dir.
func replaceable(dir string) bool {
	const writeOK = 2
	return syscall.Access(dir, writeOK) == nil
}
