package run

import (
	"errors"
	"syscall"
	"testing"

	"github.com/stainless-code/verdict/internal/hostsandbox"
)

// The same copy with a real clone.
func TestACopyIsClonedOnMacOS(t *testing.T) {
	t.Parallel()
	files := manyFiles()
	ws, root := fakeCanonical(t, files)
	cloned := false
	ws.clone = func(from, to string) error {
		err := hostsandbox.CloneDir(from, to)
		cloned = err == nil
		if errors.Is(err, syscall.ENOTSUP) {
			t.Skipf("this disk cannot clone: %v", err)
		}
		return err
	}
	v, strays := viewOf(t, ws, root)
	if !cloned {
		t.Fatal("the copy was made file by file")
	}
	for rel, body := range files {
		requireCopied(t, ws, v, rel, body)
	}
	shut(t, v)
	wantStrays(t, strays())
}
