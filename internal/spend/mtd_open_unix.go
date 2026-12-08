//go:build unix

package spend

import (
	"os"
	"syscall"
)

// openNoBlock opens name below root without waiting for a writer: a
// bundle file replaced by a FIFO after any earlier listing cannot hang
// the scan. The caller fstats the descriptor and refuses anything that
// is not regular before reading.
func openNoBlock(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:wrapcheck // the reader names the cause
}
