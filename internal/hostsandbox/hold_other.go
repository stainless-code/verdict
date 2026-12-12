//go:build !linux && !darwin

package hostsandbox

import (
	"os"
	"path/filepath"
)

const heldFlags = os.O_RDONLY

// openHeld goes through the parent's [os.Root], whose handle on Windows lets
// others still rename and remove what is held.
func openHeld(path string) (*os.File, error) {
	path = filepath.Clean(path)
	dir, name := filepath.Dir(path), filepath.Base(path)
	if dir == path {
		name = "."
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller words the failure
	}
	defer func() { _ = root.Close() }()
	h, err := HoldIn(root, name)
	if err != nil {
		return nil, err
	}
	return h.file, nil
}
