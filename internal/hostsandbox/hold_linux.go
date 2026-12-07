package hostsandbox

import (
	"os"
	"syscall"
)

// openPath is O_PATH, which package syscall does not name; it has this value
// on every Linux architecture Go builds for.
const openPath = 0x200000

// openHeld opens what path names, a link itself rather than its target,
// without reading it or waiting for a FIFO's other end.
func openHeld(path string) (*os.File, error) {
	return os.OpenFile(path, openPath|syscall.O_NOFOLLOW, 0) //nolint:wrapcheck // a failure holds nothing
}
