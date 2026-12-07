package hostsandbox

import (
	"os"
	"syscall"
)

// heldFlags open a file without waiting for a FIFO. A file this user cannot
// read is not held.
const heldFlags = os.O_RDONLY | syscall.O_NONBLOCK

func openHeld(path string) (*os.File, error) {
	// O_SYMLINK opens a link itself.
	return os.OpenFile(path, heldFlags|syscall.O_SYMLINK, 0) //nolint:wrapcheck // the caller words the failure
}
