package extensioncore

import (
	"syscall"

	"github.com/stainless-code/verdict/internal/jq"
)

const (
	tmpfsMagic = 0x01021994
	ramfsMagic = 0x858458f6
)

func onDisk(dir string) error {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil {
		return jq.Sealed("tell what filesystem holds "+dir, err)
	}
	if kind := int64(fs.Type); kind == tmpfsMagic || kind == ramfsMagic { //nolint:unconvert // Type is narrower on some architectures
		return jq.NewErrf("%s is held in memory, which the memory limit cannot count — set XDG_CACHE_HOME to a directory on disk", dir)
	}
	return nil
}
