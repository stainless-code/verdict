//go:build !darwin

package hostsandbox

import "errors"

// CloneDir is for macOS alone.
func CloneDir(_, _ string) error { return errors.ErrUnsupported }
