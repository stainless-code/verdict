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
	// A trailing separator would split off the last element twice.
	path = filepath.Clean(path)
	dir, name := filepath.Dir(path), filepath.Base(path)
	if dir == path {
		name = "." // a volume root has no parent to open it from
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
