//go:build !linux

package hostsandbox

import (
	"errors"
	"os"
)

// openHeld is Linux's alone, as bwrap is: elsewhere nothing is held, and a
// gate matches only what a path names when it checks.
func openHeld(string) (*os.File, error) { return nil, errors.ErrUnsupported }
