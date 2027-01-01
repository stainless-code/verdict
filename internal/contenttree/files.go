package contenttree

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

const opCreate = "create "

const goosWindows = "windows"

const (
	dirPerm       os.FileMode = 0o755
	filePerm      os.FileMode = 0o644
	execPerm      os.FileMode = 0o755
	ownerDirPerm  os.FileMode = 0o700
	ownerFilePerm os.FileMode = 0o600
)

func perm(exec bool) os.FileMode {
	if exec {
		return execPerm
	}
	return filePerm
}

func writeFile(to string, body []byte, exec bool) error {
	if err := storepath.MkdirAll(filepath.Dir(to), dirPerm); err != nil {
		return jq.Sealed(opCreate+filepath.Dir(to), err)
	}
	file, err := createNew(to, exec)
	if err != nil {
		return jq.Sealed(opCreate+to, err)
	}
	_, err = file.Write(body)
	if err := errors.Join(err, file.Close()); err != nil {
		return jq.Sealed("write "+to, err)
	}
	return nil
}

// createNew creates a file of a copy. Nothing may have its name yet, not even a
// link: two paths of the index can be one name on the disk.
func createNew(to string, exec bool) (*os.File, error) {
	return os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm(exec)) //nolint:wrapcheck // the callers name the file
}

func moveEntries(staging, dest string) error {
	names, err := os.ReadDir(staging)
	if err != nil {
		return jq.Sealed("read "+staging, err)
	}
	for _, d := range names {
		if err := os.Rename(filepath.Join(staging, d.Name()), filepath.Join(dest, d.Name())); err != nil {
			return jq.Sealed("move "+d.Name()+" into the snapshot", err)
		}
	}
	return nil
}

// RemoveTree removes dir even if a command made its tree read-only. Only the
// mode of a directory keeps what is in it from being deleted, except where a
// file's own does too (Windows refuses a read-only file in some places): then
// every file gets it back as well. Symlinks are never followed.
func RemoveTree(dir string) error {
	dirErrs := giveBack(dir, fs.DirEntry.IsDir)
	first := storepath.RemoveAll(dir)
	if first == nil {
		return nil
	}
	errs := giveBack(dir, func(fs.DirEntry) bool { return true })
	if err := storepath.RemoveAll(dir); err != nil {
		return jq.Sealed("remove "+dir, errors.Join(err, dirErrs, errs))
	}
	return nil
}

// giveBack makes what which picks writable for its owner again.
func giveBack(dir string, which func(fs.DirEntry) bool) error {
	var errs []error
	walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || which(d) {
			errs = append(errs, ownerWritable(path, d, err))
		}
		return nil
	})
	return errors.Join(append(errs, walkErr)...) //nolint:wrapcheck // joined and sealed by RemoveTree
}

func ownerWritable(path string, d fs.DirEntry, walkErr error) error {
	switch {
	case walkErr != nil:
		return walkErr
	case d.IsDir():
		return os.Chmod(path, ownerDirPerm) //nolint:wrapcheck // joined and sealed by RemoveTree
	case d.Type().IsRegular():
		return os.Chmod(path, ownerFilePerm) //nolint:wrapcheck // joined and sealed by RemoveTree
	}
	return nil
}

func tempIndex() (string, func(), error) {
	dir, err := os.MkdirTemp("", "verdict-index-")
	if err != nil {
		return "", nil, jq.Sealed("create a throwaway index", err)
	}
	return filepath.Join(dir, "index"), func() { _ = storepath.RemoveAll(dir) }, nil
}
