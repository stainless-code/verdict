package hostsandbox

import (
	"errors"
	"io/fs"
	"os"
)

// A remembered device and inode number prove nothing about a file nobody holds:
// ext4 gives the number of a removed one to the next made. So an identity that
// is compared later comes from a [Held] file, closed only after the comparison.

// Held is a file or directory kept open, so that no other has its device and
// inode number until [Held.Close].
type Held struct {
	Info fs.FileInfo // taken from the open descriptor
	file *os.File
}

// ErrNotItself is a name [HoldIn] cannot hold as itself: a link, or one swapped
// while it was opened.
var ErrNotItself = errors.New("is a link, or changed while it was opened")

// Hold keeps what path names open, a link itself rather than its target
// (on Windows a link is [ErrNotItself]). It reads nothing and does not
// wait for a FIFO's other end.
func Hold(path string) (*Held, error) {
	return held(openHeld(path))
}

// HoldIn is [Hold] below root, for a name that is no link. [os.Root]
// follows one that stays inside it, so what is held must be what name itself
// names.
func HoldIn(root *os.Root, name string) (*Held, error) {
	entry, err := root.Lstat(name)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller words the failure
	}
	if entry.Mode()&fs.ModeSymlink != 0 {
		return nil, ErrNotItself //nolint:wrapcheck // as above
	}
	h, err := held(root.OpenFile(name, heldFlags, 0))
	if err != nil {
		return nil, err
	}
	if entry, err = root.Lstat(name); err != nil || !SameFile(entry, h.Info) {
		h.Close()
		return nil, ErrNotItself //nolint:wrapcheck // as above
	}
	return h, nil
}

func held(f *os.File, err error) (*Held, error) {
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err //nolint:wrapcheck // the caller words the failure
	}
	// Windows loads a file's identity on the first comparison, by path.
	_ = os.SameFile(info, info)
	return &Held{Info: info, file: f}, nil
}

// Close releases the file; a nil Held holds none.
func (h *Held) Close() {
	if h != nil {
		_ = h.file.Close()
	}
}

// SameFile reports whether got is the file want, neither being a link: one made
// since may have the inode number of what it replaced.
func SameFile(got, want fs.FileInfo) bool {
	return got != nil && want != nil && (got.Mode()|want.Mode())&fs.ModeSymlink == 0 && os.SameFile(got, want)
}
