//go:build !windows

package skill

import "syscall"

func writableDir(dir string) bool {
	return syscall.Access(dir, 2) == nil
}
