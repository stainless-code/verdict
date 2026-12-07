//go:build !unix

package readcommon

import (
	"io/fs"
	"os"

	"github.com/stainless-code/verdict/internal/noblock"
)

// OpenNoBlock opens path. A non-unix filesystem carries no FIFO namespace
// (Windows named pipes live under \\.\pipe), so the plain open cannot wait for
// a writer; the caller still fstats and refuses a non-regular file.
func OpenNoBlock(path string) (*os.File, error) {
	f, err := noblock.Open(path)
	if err != nil {
		return nil, openError("open", err)
	}
	return f, nil
}

// OpenNoBlockIn opens a file below root. A non-unix filesystem carries no
// FIFO namespace; the caller still fstats and refuses a non-regular file.
func OpenNoBlockIn(root *os.Root, name string) (*os.File, error) {
	f, err := root.OpenFile(name, os.O_RDONLY, 0)
	if err != nil {
		return nil, openError("open", err)
	}
	return f, nil
}

// OpenNoFollowIn opens a file below root and refuses a final symlink with
// [ErrSymlinkPath]. A non-unix filesystem carries no FIFO namespace and no
// O_NOFOLLOW, so the leaf is lstat-checked before the open, which a link to
// nothing would otherwise get past, and looked up again after it. Missing
// files preserve [fs.ErrNotExist].
func OpenNoFollowIn(root *os.Root, name string) (*os.File, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, openError("lstat", err)
	}
	if before.Mode()&fs.ModeSymlink != 0 {
		return nil, ErrSymlinkPath
	}
	noFollowOpening()
	f, err := OpenNoBlockIn(root, name)
	if err != nil {
		return nil, err
	}
	return openedLeaf(root, name, f)
}

// noFollowOpening runs between the leaf's lstat and its open, where a swap
// lands. It is a seam only because a test cannot otherwise stage one there;
// nothing else may replace it.
var noFollowOpening = func() {}
