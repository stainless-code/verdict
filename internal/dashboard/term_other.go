//go:build !linux && !darwin && !windows && !freebsd && !netbsd && !openbsd && !dragonfly

package dashboard

import "os"

func openTTY(_, _ *os.File) (tty, error) {
	return nil, errNoTTY
}

func termSize(_ *os.File) (cols, rows int, ok bool) {
	return 0, 0, false
}
