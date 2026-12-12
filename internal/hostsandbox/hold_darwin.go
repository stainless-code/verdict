package hostsandbox

import (
	"os"
	"syscall"
)

const heldFlags = os.O_RDONLY | syscall.O_NONBLOCK

func openHeld(path string) (*os.File, error) {
	return os.OpenFile(path, heldFlags|syscall.O_SYMLINK, 0) //nolint:wrapcheck // the caller words the failure
}
