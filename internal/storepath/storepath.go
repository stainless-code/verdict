// Package storepath is the one confinement rule for verdict's store: from
// `.verdict` down, a directory on the way to a lock or a write is a real
// directory, never a link, so nothing verdict writes or removes lands outside
// the repository it belongs to. Every mkdir, removal, lock and atomic write
// asks here first. A path with no `.verdict` element is none of its business.
// A ".." after `.verdict`, or among the elements [CheckTail] looks at, is
// refused outright, and no path is cleaned before the look.
//
// The look is by name, so it stops a link that is there when the writer
// arrives, not one swapped in between the look and the write.
package storepath

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// slash is the separator [elements] splits on.
const slash = "/"

// home is the directory name every store starts at.
const home = ".verdict"

// installDir is the one directory under a `.verdict` that is no store:
// `~/.verdict/bin` holds the installed binary, and its owner may link it.
const installDir = "bin"

// ErrLinked marks a link where the store needs a real file or directory. Its
// message names the remedy, so a caller adds none.
var ErrLinked = errors.New("is a symlink: refusing to write through it")

// Linked is the refusal for the link at path.
func Linked(path string) error {
	//nolint:wrapcheck // the package's own sentinel
	return fmt.Errorf("%s %w; replace the link with a real file or directory, then re-run", path, ErrLinked)
}

// ErrClimbs marks a store path with a ".." where the look would trust the
// elements before it: below `.verdict`, or in the tail [CheckTail] checks.
var ErrClimbs = errors.New(`holds "..": refusing to follow it`)

// IsLink reports a mode that leads somewhere else: a symlink, or the Windows
// junction Go reports as irregular and not a directory.
func IsLink(mode fs.FileMode) bool {
	return mode&fs.ModeSymlink != 0 || mode&fs.ModeIrregular != 0 && !mode.IsDir()
}

// Check refuses a store path whose parent directories include a link. The last
// element is the caller's: a file, or the link it means to remove.
func Check(path string) error {
	parts := elements(path)
	return walk(path, parts, len(parts)-1)
}

// CheckDir refuses a store directory that is a link or sits below one. What is
// missing is fine, as is a file where a directory belongs: the write that
// follows creates the one and fails on the other.
func CheckDir(dir string) error {
	parts := elements(dir)
	return walk(dir, parts, len(parts))
}

// elements splits path as written. Nothing is cleaned first: a cleaned path
// drops a ".." that the kernel applies only after it has followed the link
// before it.
func elements(path string) []string { return strings.Split(filepath.ToSlash(path), slash) }

// walk looks at parts from `.verdict` down to, but not including, end.
func walk(path string, parts []string, end int) error {
	if err := refuseClimb(path, parts); err != nil {
		return err
	}
	for i := storeStart(parts); i < end; i++ {
		more, err := checkElement(strings.Join(parts[:i+1], slash))
		if !more {
			return err
		}
	}
	return nil
}

// refuseClimb refuses a ".." anywhere after `.verdict`. verdict builds none,
// and one past a link leaves the directory the look would have passed.
func refuseClimb(path string, parts []string) error {
	i := slices.IndexFunc(parts, isHome)
	if i < 0 {
		return nil
	}
	return refuseDotDot(path, parts[i:])
}

// refuseDotDot refuses a ".." among parts.
func refuseDotDot(path string, parts []string) error {
	if !slices.Contains(parts, "..") {
		return nil
	}
	//nolint:wrapcheck // the package's own sentinel
	return fmt.Errorf("%s %w; name the file without \"..\", then re-run", path, ErrClimbs)
}

func isHome(name string) bool { return strings.EqualFold(name, home) }

// storeStart is the first `.verdict` that is not the install directory's own,
// or len(parts) when there is none.
func storeStart(parts []string) int {
	for i, name := range parts {
		if isHome(name) && (i+1 == len(parts) || !isInstallDir(parts[i+1])) {
			return i
		}
	}
	return len(parts)
}

// isInstallDir matches `bin` as the platform's installer would find it.
func isInstallDir(name string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(name, installDir)
	}
	return name == installDir
}

func checkElement(path string) (more bool, err error) {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, err //nolint:wrapcheck // the path error names the element
	case IsLink(info.Mode()):
		return false, Linked(filepath.FromSlash(path))
	}
	return info.IsDir(), nil
}

// CheckFile is [Check] for a file about to be opened in place: a link at path
// itself is refused too, because the open would follow it.
func CheckFile(path string) error {
	if err := Check(path); err != nil {
		return err
	}
	_, err := checkElement(filepath.ToSlash(path))
	return err
}

// CheckTail refuses a link, or a ".." wherever it sits, among the last n
// elements of dir: the directories a store outside any `.verdict`, the review
// journal, creates for itself.
func CheckTail(dir string, n int) error {
	parts := elements(strings.TrimRight(filepath.ToSlash(dir), slash))
	if err := refuseClimb(dir, parts); err != nil {
		return err
	}
	start := max(len(parts)-n, 0)
	if err := refuseDotDot(dir, parts[start:]); err != nil {
		return err
	}
	for i := start; i < len(parts); i++ {
		if _, err := checkElement(strings.Join(parts[:i+1], slash)); err != nil {
			return err
		}
	}
	return nil
}

// MkdirTemp is [os.MkdirTemp] behind [CheckDir].
func MkdirTemp(dir, pattern string) (string, error) {
	if err := CheckDir(dir); err != nil {
		return "", err
	}
	return os.MkdirTemp(dir, pattern) //nolint:wrapcheck // the caller names the directory
}

// MkdirAll is [os.MkdirAll] behind [CheckDir].
func MkdirAll(dir string, perm fs.FileMode) error {
	if err := CheckDir(dir); err != nil {
		return err
	}
	return os.MkdirAll(dir, perm) //nolint:wrapcheck // the caller names the directory
}

// Mkdir is [os.Mkdir] behind [CheckDir]: a link already at dir is refused as
// one, never answered with [fs.ErrExist] for a caller to write into.
func Mkdir(dir string, perm fs.FileMode) error {
	if err := CheckDir(dir); err != nil {
		return err
	}
	return os.Mkdir(dir, perm) //nolint:wrapcheck // the caller names the directory
}

// Remove is [os.Remove] behind [Check]. A link at path itself is removed, not
// followed.
func Remove(path string) error {
	if err := Check(path); err != nil {
		return err
	}
	return os.Remove(path) //nolint:wrapcheck // the caller reads the path error
}

// RemoveAll is [os.RemoveAll] behind [Check]. A link at path itself is
// removed, not followed.
func RemoveAll(path string) error {
	if err := Check(path); err != nil {
		return err
	}
	return os.RemoveAll(path) //nolint:wrapcheck // the caller reads the path error
}

// OpenRoot is [os.OpenRoot] behind [CheckDir]: a root confines what is under
// it, not the way to it, so a root that will be written through asks first.
func OpenRoot(dir string) (*os.Root, error) {
	if err := CheckDir(dir); err != nil {
		return nil, err
	}
	return os.OpenRoot(dir) //nolint:wrapcheck // the caller names the directory
}
