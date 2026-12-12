//go:build darwin

package run

import (
	"fmt"
	"io/fs"
	"syscall"
)

func identity(info fs.FileInfo) string {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d:%d.%d", st.Ino, st.Ctimespec.Sec, st.Ctimespec.Nsec)
}
