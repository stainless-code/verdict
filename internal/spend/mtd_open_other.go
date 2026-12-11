//go:build !unix

package spend

import "os"

func openNoBlock(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY, 0) //nolint:wrapcheck // the reader names the cause
}
