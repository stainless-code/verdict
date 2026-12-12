package extensioncore

import (
	"strings"
	"testing"
)

func TestARunDirectoryInMemoryIsRefused(t *testing.T) {
	t.Parallel()
	_, err := (&box{tmp: "/dev/shm"}).bwrap()
	if err == nil || !strings.Contains(err.Error(), "/dev/shm is held in memory") ||
		!strings.Contains(err.Error(), "set XDG_CACHE_HOME to a directory on disk") {
		t.Errorf("bwrap of a run directory in memory = %v, want it refused", err)
	}
	if err := onDisk("."); err != nil {
		t.Errorf("the source directory: %v", err)
	}
}
