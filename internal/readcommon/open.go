package readcommon

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
)

// ErrNotRegular reports a descriptor that is not a regular file.
var ErrNotRegular = errors.New("not a regular file")

// ReadRegularCapped opens file without blocking, refuses anything that is not
// a regular file once opened, and reads at most maxBytes. The open is the
// check, so a regular file swapped for a FIFO after an earlier stat cannot
// block the request. It preserves [fs.ErrNotExist] for absent inputs.
func ReadRegularCapped(file string, maxBytes int64) ([]byte, error) {
	f, err := OpenNoBlock(file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, jq.Sealed("stat regular input", err)
	}
	if !info.Mode().IsRegular() {
		return nil, ErrNotRegular //nolint:wrapcheck // local sentinel for a non-regular descriptor
	}
	raw, err := jq.Capped(f, maxBytes)
	if err != nil {
		return nil, fmt.Errorf("read regular input: %w", err) //nolint:wrapcheck // %w keeps ErrTooLarge visible
	}
	return raw, nil
}

func openError(label string, err error) error {
	if errors.Is(err, ErrSymlinkPath) {
		return ErrSymlinkPath
	}
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w", label, err) //nolint:wrapcheck // preserves the documented missing-file inspection contract
	}
	return jq.Sealed(label, err)
}

// OpenNoFollowIn opens a file below root without waiting for a writer, and
// refuses a final symlink with [ErrSymlinkPath]. The caller still fstats the
// descriptor and refuses anything but a regular file.
//
// [os.Root] follows a final link that stays inside it whatever the open flags
// say, and reports what it finds at the other end, so the name is looked at
// before the open and again after it, whether or not it opened. Only the first
// look can answer [fs.ErrNotExist]: a name that changes under the open is
// refused, never read as missing.
func OpenNoFollowIn(root *os.Root, name string) (*os.File, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, openError(noFollow, Missing(root, name, err))
	}
	if before.Mode()&fs.ModeSymlink != 0 {
		return nil, ErrSymlinkPath
	}
	freezeFileID(before)
	f, err := openLeaf(root, name)
	if err == nil {
		return openedLeaf(root, name, f)
	}
	// Nothing holds before: a new file with its number only keeps err, which
	// is not "missing" here.
	now, lerr := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || lerr != nil || !hostsandbox.SameFile(now, before) {
		return nil, ErrSymlinkPath
	}
	return nil, openError(noFollow, err)
}

const noFollow = "open without following symlinks"

// openLeaf is the open between [OpenNoFollowIn]'s two looks at the name, where
// a swap lands. It is a seam only because a test cannot otherwise stage one
// there; nothing else may replace it.
var openLeaf = func(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, readFlags, 0)
}

// openedLeaf is f when it is what name names, and no link. f is open, so no
// file made since has its number.
func openedLeaf(root *os.Root, name string, f *os.File) (*os.File, error) {
	opened, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, openError(noFollow, err)
	}
	if now, err := root.Lstat(name); err != nil || !hostsandbox.SameFile(now, opened) {
		_ = f.Close()
		return nil, ErrSymlinkPath
	}
	return f, nil
}

// Missing is err for a name below root that was not reached, unless err says
// nothing is there while something is: a link on the way that leads nowhere,
// or an entry that has appeared since. Those are [ErrSymlinkPath], so a link
// swapped in never reads as a missing file.
func Missing(root *os.Root, name string, err error) error {
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	at := ""
	for part := range strings.SplitSeq(filepath.ToSlash(name), slash) {
		at = path.Join(at, part)
		info, lerr := root.Lstat(at)
		switch {
		case errors.Is(lerr, fs.ErrNotExist):
			return err
		case lerr != nil:
			return ErrSymlinkPath
		case info.Mode()&fs.ModeSymlink != 0:
			if _, serr := root.Stat(at); serr != nil {
				return ErrSymlinkPath
			}
		}
	}
	return ErrSymlinkPath
}
