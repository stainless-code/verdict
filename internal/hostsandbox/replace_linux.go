package hostsandbox

import "os"

// replaceable reports whether this user can rename or recreate an entry of dir,
// now or after making it writable, which its owner can.
func replaceable(dir string) bool {
	info, err := os.Lstat(dir)
	return err == nil && writable(dir, info)
}
