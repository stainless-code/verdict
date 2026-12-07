//go:build unix

package readcommon

import (
	"os"
	"syscall"

	"github.com/stainless-code/verdict/internal/noblock"
)

// readFlags open a file for reading without waiting for a writer.
const readFlags = os.O_RDONLY | syscall.O_NONBLOCK

// OpenNoBlock opens path without waiting for a writer. A path the operator
// controls can become a FIFO after any earlier stat, and a blocking open would
// wait for a writer that never comes. The caller must fstat the descriptor and
// refuse anything that is not a regular file before reading.
// Missing files preserve [fs.ErrNotExist].
func OpenNoBlock(path string) (*os.File, error) {
	f, err := noblock.Open(path)
	if err != nil {
		return nil, openError("open without blocking", err)
	}
	return f, nil
}

// OpenNoBlockIn opens a file below root without waiting for a writer. The
// caller must fstat the descriptor and refuse anything but a regular file.
// A link is followed; one that leads nowhere is [ErrSymlinkPath], not
// [fs.ErrNotExist].
func OpenNoBlockIn(root *os.Root, name string) (*os.File, error) {
	f, err := root.OpenFile(name, readFlags, 0)
	if err != nil {
		return nil, openError("open without blocking", Missing(root, name, err))
	}
	return f, nil
}
