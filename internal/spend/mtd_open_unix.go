//go:build unix

package spend

import (
	"os"
	"syscall"
)

func openNoBlock(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:wrapcheck // the reader names the cause
}
