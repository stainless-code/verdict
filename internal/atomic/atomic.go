// Package atomic owns every store write: temp file in the target directory,
// fsync, close, rename over the target, then a best-effort directory fsync.
// Nothing is ever truncated in place, so a crash lands on either the old or
// the new bytes, never a torn middle. Every verb shares this one path, and
// with it the bounded retry for the two calls a Windows replace makes
// transient: the rename itself and a reader's open racing it. No write passes
// a linked store directory ([storepath]).
package atomic

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// The bounded retry a replace and the reads racing one share. A lock that
// outlives it is a real failure, never a hang.
const (
	// retryAttempts bounds the retry.
	retryAttempts = 20
	// retryBackoff is the first wait between attempts; it doubles up to
	// retryMaxBackoff (~1.6s total across retryAttempts).
	retryBackoff = 5 * time.Millisecond
	// retryMaxBackoff caps the exponential wait.
	retryMaxBackoff = 100 * time.Millisecond
)

const storeFileMode = 0o644

const errSidecarMode = 0o600

const opWrite = "atomic write "

const opDirectWrite = "write "

const tempAttempts = 100

const stagedMode = 0o600

// unconfined carries the store rule's refusal of one write, unsealed so a
// caller can match [storepath.ErrLinked] and add no remedy of its own.
func unconfined(op string, err error) error {
	return fmt.Errorf("%s: %w", op, err) //nolint:wrapcheck // the store rule's own sentence
}

// ReadFileRetry reads path, waiting out the transient denials a concurrent
// atomic replace of the same path provokes: the replacer lands the new bytes by
// renaming a staged file over the target, which holds that target with DELETE
// access for a few microseconds and denies a reader's open outright, so a
// shared file's reader and writer must not see each other's window as a
// permanent failure. POSIX has no such window, so the loop there is one pass. A
// permanent failure, a missing file included, comes back unchanged.
func ReadFileRetry(path string) ([]byte, error) {
	wait := retryBackoff
	for attempt := 1; ; attempt++ {
		raw, err := os.ReadFile(path)
		if err == nil || attempt == retryAttempts || !transientFileLock(err) {
			//nolint:wrapcheck // the caller seals the read error in its own sentence
			return raw, err
		}
		time.Sleep(wait)
		wait = min(wait*2, retryMaxBackoff)
	}
}

// Transient reports a file call that failed only because a concurrent replace
// or scanner held the file for a moment. It is never true on POSIX.
func Transient(err error) bool { return transientFileLock(err) }

// WriteFile writes data to path atomically with mode 0o644 (the
// umask-022 default for store files). The temp file lives in the target
// directory so the rename never crosses filesystems.
func WriteFile(path string, data []byte) error {
	return writeFile(path, data, storeFileMode, nil)
}

// WriteFileKeepingModTime writes data atomically and leaves the modification
// time the file already had, because some readers anchor on it: the measured
// usage join attaches the session whose window brackets a cost file's mtime, so
// a rewrite that moves the stamp can silently drop a paid measurement.
func WriteFileKeepingModTime(path string, data []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		return writeFile(path, data, storeFileMode, nil)
	}
	stamp := func(staged string) error {
		// Both stamps take the modification time: atime is not portable, and a
		// rewrite is not a read, so the value is only a carrier here.
		return os.Chtimes(staged, info.ModTime(), info.ModTime())
	}
	return writeFile(path, data, storeFileMode, stamp)
}

// WriteFileMode writes data to path atomically with an explicit mode, for
// payload files that must land executable (the skill shim, schema validator).
func WriteFileMode(path string, data []byte, mode os.FileMode) error {
	return writeFile(path, data, mode, nil)
}

// WriteFileIn writes data atomically at name inside root with the store mode.
func WriteFileIn(root *os.Root, name string, data []byte) error {
	return WriteFileModeIn(root, name, data, storeFileMode)
}

// WriteFileModeIn writes data atomically at name inside root with an explicit
// mode. The staged temp file and the rename both stay in root, so a parent
// that escapes through a symlink fails the write instead of following it.
func WriteFileModeIn(root *os.Root, name string, data []byte, mode os.FileMode) error {
	return writeFileIn(root, name, data, mode, time.Time{})
}

// WriteFileModeInAt is [WriteFileModeIn] with the file's modification time set
// to mtime on the staged file before the rename, so the file never exists at
// name with any other time.
func WriteFileModeInAt(root *os.Root, name string, data []byte, mode os.FileMode, mtime time.Time) error {
	return writeFileIn(root, name, data, mode, mtime)
}

// writeFileIn stages data beside name inside root, stamps it with mtime
// unless that is zero, and renames it into place.
func writeFileIn(root *os.Root, name string, data []byte, mode os.FileMode, mtime time.Time) error {
	dir := beside(name)
	path := filepath.Join(root.Name(), name) // for the messages
	if err := storepath.Check(within(root, name)); err != nil {
		return unconfined(opWrite+path, err)
	}
	staged, err := stageIn(root, path, dir, data, mode, mtime)
	if err != nil {
		return err
	}
	defer func() { root.Remove(staged) }() //nolint:errcheck // already renamed on the success path; cleanup rules
	if err := replaceRootFile(root, staged, name); err != nil {
		return jq.Sealed(opWrite+path, err)
	}
	fsyncRootDir(root, dir)
	return nil
}

// WriteErrSidecar writes one command-stderr debug sidecar atomically with
// mode 0o600: the bytes can carry token-adjacent forge diagnostics and are
// debug residue, never published bundle content.
func WriteErrSidecar(path string, data []byte) error {
	return writeFile(path, data, errSidecarMode, nil)
}

// beside names the directory holding path, spelled as path spells it and
// ending in a separator. [filepath.Dir] would clean it, and a cleaned path
// drops a ".." that the kernel applies only after it has followed the link
// before it.
func beside(path string) string {
	dir, _ := filepath.Split(path)
	if dir == filepath.VolumeName(path) { // a bare name
		return dir + "." + string(filepath.Separator)
	}
	return dir
}

// within spells name under root as root will resolve it, uncleaned.
func within(root *os.Root, name string) string {
	return root.Name() + string(filepath.Separator) + name
}

// writeFile stages data beside path and renames it into place. stamp, when set,
// runs on the staged file before the rename, so a caller can carry a property
// the rename would otherwise reset (a modification time) without ever exposing
// a moment where the file lacks it.
func writeFile(path string, data []byte, mode os.FileMode, stamp func(string) error) error {
	if err := storepath.Check(path); err != nil {
		return unconfined(opWrite+path, err)
	}
	dir := beside(path)
	tmpName, err := stage(path, dir, data, mode, stamp)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmpName) }() // already renamed on the success path; cleanup rules
	if err := replaceFile(tmpName, path); err != nil {
		return jq.Sealed(opWrite+path, err)
	}
	fsyncDir(dir)
	return nil
}

// stage writes data into a fresh temp file in dir with mode and the optional
// stamp applied, returning its name. A failure removes the partial file and
// comes back sealed, so no caller inherits cleanup or wrapping.
func stage(path, dir string, data []byte, mode os.FileMode, stamp func(string) error) (string, error) {
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return "", jq.Sealed(opWrite+path, err)
	}
	name := tmp.Name()
	if err := sealStaged(path, tmp, data, mode, stamp); err != nil {
		_ = os.Remove(name) // the staged bytes are dead; cleanup rules
		return "", err
	}
	return name, nil
}

// sealStaged finishes the staged file: the bytes, the sync, the mode, and the
// caller's stamp.
func sealStaged(path string, tmp *os.File, data []byte, mode os.FileMode, stamp func(string) error) error {
	if err := writeStaged(path, tmp, data); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return jq.Sealed(opWrite+path, err)
	}
	if stamp == nil {
		return nil
	}
	if err := stamp(tmp.Name()); err != nil {
		return jq.Sealed(opWrite+path, err)
	}
	return nil
}

func writeStaged(path string, tmp *os.File, data []byte) error {
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close() // write error already rules; close adds nothing
		return jq.Sealed(opWrite+path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close() // sync error already rules; close adds nothing
		return jq.Sealed(opWrite+path, err)
	}
	if err := tmp.Close(); err != nil {
		return jq.Sealed(opWrite+path, err)
	}
	return nil
}

// stageIn writes data into a fresh temp file under dir inside root, returning
// its root-relative name. A failure removes the partial file and comes back
// sealed, so no caller inherits cleanup or wrapping.
func stageIn(root *os.Root, path, dir string, data []byte, mode os.FileMode, mtime time.Time) (string, error) {
	name, tmp, err := createStaged(root, path, dir)
	if err != nil {
		return "", err
	}
	if err := sealRootStaged(root, path, tmp, name, data, mode, mtime); err != nil {
		root.Remove(name) //nolint:errcheck // the staged bytes are dead; cleanup rules
		return "", err
	}
	return name, nil
}

func createStaged(root *os.Root, path, dir string) (string, *os.File, error) {
	for range tempAttempts {
		base, err := tempName(path)
		if err != nil {
			return "", nil, err
		}
		name := dir + base
		tmp, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, stagedMode)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", nil, jq.Sealed(opWrite+path, err)
		}
		return name, tmp, nil
	}
	return "", nil, jq.Sealed(opWrite+path, errors.New("cannot allocate a temp file"))
}

func sealRootStaged(root *os.Root, path string, tmp *os.File, name string, data []byte, mode os.FileMode,
	mtime time.Time,
) error {
	if err := writeStaged(path, tmp, data); err != nil {
		return err
	}
	if err := root.Chmod(name, mode); err != nil {
		return jq.Sealed(opWrite+path, err)
	}
	if mtime.IsZero() {
		return nil
	}
	if err := root.Chtimes(name, mtime, mtime); err != nil {
		return jq.Sealed(opWrite+path, err)
	}
	return nil
}

func tempName(path string) (string, error) {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", jq.Sealed(opWrite+path, err)
	}
	return ".tmp-" + hex.EncodeToString(suffix[:]), nil
}

func fsyncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	defer func() { _ = d.Close() }() // best-effort dir fsync; failure must not fail the write
	_ = d.Sync()                     //nolint:errcheck // best-effort dir fsync; failure must not fail the write
}

func fsyncRootDir(root *os.Root, dir string) {
	d, err := root.Open(dir)
	if err != nil {
		return
	}
	defer func() { _ = d.Close() }() // best-effort dir fsync; failure must not fail the write
	_ = d.Sync()                     //nolint:errcheck // best-effort dir fsync; failure must not fail the write
}

// Replace renames from onto to with the platform's replace semantics. Unix
// uses an atomic rename; Windows retries the transient sharing/access
// denials an antivirus or indexer can hold on the destination, then gives
// up. Callers stage on the destination filesystem first.
func Replace(from, to string) error {
	for _, path := range []string{from, to} {
		if err := storepath.Check(path); err != nil {
			return unconfined("replace "+path, err)
		}
	}
	return replaceFile(from, to)
}

// WriteThrough writes data atomically to a path the operator named, which may
// be a symlink or a node that cannot be replaced. A regular file — or the
// file a symlink chain ends at — gets the temp+rename path with its existing
// mode kept, so the link survives and only its target changes; a device, FIFO,
// socket, directory or dangling link keeps the direct write, because a rename
// would replace the node itself instead of writing through it.
func WriteThrough(path string, data []byte, mode os.FileMode) error {
	if err := storepath.Check(path); err != nil {
		return unconfined(opDirectWrite+path, err)
	}
	target, perm, ok := replaceable(path)
	if !ok {
		if err := os.WriteFile(path, data, mode); err != nil {
			return jq.Sealed(opDirectWrite+path, err)
		}
		return nil
	}
	if perm == 0 {
		perm = mode
	}
	return writeFile(target, data, perm, nil)
}

// replaceable reports the regular file a rename may replace: path itself, or
// the file a symlink chain ends at. perm is that file's mode, or zero when the
// path does not exist yet and the caller's mode applies. ok is false for
// every node a rename must not replace and for a link that leads nowhere.
func replaceable(path string) (target string, perm os.FileMode, ok bool) {
	fi, err := os.Lstat(path)
	if err != nil {
		return path, 0, errors.Is(err, fs.ErrNotExist)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		if path, err = filepath.EvalSymlinks(path); err != nil {
			return "", 0, false
		}
		if fi, err = os.Stat(path); err != nil {
			return "", 0, false
		}
	}
	if !fi.Mode().IsRegular() {
		return "", 0, false
	}
	return path, fi.Mode().Perm(), true
}

// CreateFileModeIn publishes bytes without replacing existing evidence.
// The result is false when another file already owns the name.
func CreateFileModeIn(root *os.Root, name string, data []byte, mode os.FileMode) (bool, error) {
	path := filepath.Join(root.Name(), name) // for the messages
	if err := storepath.Check(within(root, name)); err != nil {
		return false, unconfined(opWrite+path, err)
	}
	staged, err := stageIn(root, path, beside(name), data, mode, time.Time{})
	if err != nil {
		return false, err
	}
	defer func() {
		if err := root.Remove(staged); err != nil {
			return
		}
	}()
	if err := root.Link(staged, name); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		return false, jq.Sealed(opWrite+path, err)
	}
	fsyncRootDir(root, beside(name))
	return true, nil
}
