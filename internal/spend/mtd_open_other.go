//go:build !unix

package spend

import "os"

// openNoBlock opens name below root. A non-unix filesystem carries no
// FIFO namespace, so the plain open cannot wait for a writer; the caller
// still fstats and refuses anything that is not regular.
func openNoBlock(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY, 0) //nolint:wrapcheck // the reader names the cause
}
