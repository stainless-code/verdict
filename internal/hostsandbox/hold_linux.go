package hostsandbox

import (
	"os"
	"syscall"
)

// openPath is O_PATH, which package syscall does not name; it has this value
// on every Linux architecture Go builds for. It opens a file this user cannot
// read, and a link itself.
const openPath = 0x200000

// heldFlags open a file to keep, not to read.
const heldFlags = openPath | syscall.O_NOFOLLOW

func openHeld(path string) (*os.File, error) {
	return os.OpenFile(path, heldFlags, 0) //nolint:wrapcheck // the caller words the failure
}
