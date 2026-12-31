//go:build unix

package noblock

import (
	"os"
	"syscall"
)

// Open opens path read-only with O_NONBLOCK, so opening a FIFO returns at once
// instead of waiting for a writer. The caller fstats the descriptor before
// reading; [OpenRegular] does so.
func Open(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:wrapcheck // *fs.PathError keeps fs.ErrNotExist visible
}

// OpenIn is [Open] for a file below root.
func OpenIn(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:wrapcheck // *fs.PathError semantics are os.Open's
}
