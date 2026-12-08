package extensioncore

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
)

// maxProgramBytes bounds a pinned program verdict hashes.
const maxProgramBytes = 1 << 30

// The permissions of the verified copies and of the run's directories.
const (
	copyPerm  fs.FileMode = 0o500
	dirPerm   fs.FileMode = 0o700
	execOwner fs.FileMode = 0o100
)

// OthersWrite decides what another user can write on the way to a pinned
// program or to a run's directory. It is a seam, exported for the suites of the
// packages that run extensions, whose directories lie in a shared temp.
var OthersWrite = hostsandbox.WritableByOthers

// pinned is one program the settings name, with what it should hash to.
type pinned struct{ what, path, sha256 string }

func pins(ext *config.PersonalExtension) []pinned {
	out := []pinned{{what: "the program", path: ext.Path, sha256: ext.SHA256}}
	for _, tool := range ext.Tools {
		out = append(out, pinned{what: "the tool " + tool.Name, path: tool.Path, sha256: tool.SHA256})
	}
	return out
}

// Find returns the allowlist entry name, refusing a name the settings do not
// list: nothing else makes a program runnable.
func Find(listed []config.PersonalExtension, name string) (config.PersonalExtension, error) {
	for i := range listed {
		if listed[i].Name == name {
			return listed[i], nil
		}
	}
	return config.PersonalExtension{}, refuseExtension(codeUnlisted, name, "the settings file lists no extension of that name")
}

// Check verifies every program an entry pins: a regular executable file,
// outside the reviewed checkout, that no other user can replace, with the
// recorded digest. Nothing runs.
func (h *Host) Check(ext *config.PersonalExtension) error {
	for _, pin := range pins(ext) {
		if err := h.checkPin(ext.Name, pin); err != nil {
			return err
		}
	}
	return nil
}

func (h *Host) checkPin(name string, pin pinned) error {
	info, err := os.Stat(pin.path)
	if err != nil {
		return refuseExtensionf(codeInvalid, name, "%s at %s cannot be read: %v", pin.what, pin.path, errors.Unwrap(err))
	}
	if !executable(info) {
		return refuseExtensionf(codeInvalid, name, "%s at %s is not an executable file", pin.what, pin.path)
	}
	if h.Root != "" && inCheckout(h.Root, pin.path) {
		return refuseExtensionf(codeInvalid, name, "%s at %s is inside the reviewed checkout, which could replace it", pin.what, pin.path)
	}
	at, err := hostsandbox.Replaceable(pin.path, OthersWrite)
	switch {
	case err != nil:
		return refuseExtensionf(codeInvalid, name, "%s at %s cannot be checked: %v", pin.what, pin.path, err)
	case at != "":
		return refuseExtensionf(codeInvalid, name, "%s at %s can be replaced by another user, who can write %s",
			pin.what, pin.path, at)
	}
	digest, err := hashInto(pin.path, io.Discard)
	if err != nil {
		return refuseExtensionf(codeInvalid, name, "%s at %s cannot be hashed: %v", pin.what, pin.path, err)
	}
	return checkDigest(name, pin, digest)
}

// inCheckout reports a path the checkout at root could repoint: one that
// resolves into it, or passes through it on the way, as a link inside it does.
func inCheckout(root, path string) bool {
	if contenttree.Inside(root, path) {
		return true
	}
	checkout, err := os.Stat(root)
	if err != nil {
		return false
	}
	return passesThrough(path, checkout)
}

// passesThrough reports whether a directory path is spelled through is dir.
func passesThrough(path string, dir os.FileInfo) bool {
	for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
		if info, err := os.Stat(parent); err == nil && os.SameFile(info, dir) {
			return true
		}
		if parent == filepath.Dir(parent) {
			return false
		}
	}
}

func checkDigest(name string, pin pinned, digest string) error {
	if digest == pin.sha256 {
		return nil
	}
	return refuseExtensionf(codeDigest, name, "%s at %s has sha256 %s, and the settings record %s", pin.what, pin.path, digest, pin.sha256)
}

// executable reports a regular file its owner may run.
func executable(info fs.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&execOwner != 0
}

// hashInto copies path into dst and returns the sha256 of what was copied. It
// looks at the file it opened, so one that stopped being a program since the
// path was last looked at is refused.
func hashInto(path string, dst io.Writer) (string, error) {
	// Without O_NONBLOCK, a pipe put at the path since it was looked at would
	// hold the open, before any time limit runs.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", jq.Sealed("open", err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	switch {
	case err != nil || !info.Mode().IsRegular():
		return "", jq.NewErr("it is not a regular file")
	case !executable(info):
		return "", jq.NewErr("it is not an executable file")
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(hash, dst), io.LimitReader(file, maxProgramBytes+1))
	switch {
	case err != nil:
		return "", jq.Sealed("read", err)
	case n > maxProgramBytes:
		return "", jq.NewErrf("it is over %d bytes", maxProgramBytes)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// copyPinned writes the copy the sandbox runs and checks the digest of what it
// wrote, so a file swapped after it was first read is not what runs.
func copyPinned(name string, pin pinned, to string) error {
	// No process may be forked while the copy is open for writing: the child
	// would hold it open and the kernel would refuse to run the copy.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	file, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, copyPerm)
	if err != nil {
		return refuseExtensionf(codeSandbox, name, "the copy of %s cannot be created: %v", pin.what, err)
	}
	digest, err := hashInto(pin.path, file)
	if err = errors.Join(err, file.Close()); err != nil {
		return refuseExtensionf(codeInvalid, name, "%s cannot be copied: %v", pin.what, err)
	}
	return checkDigest(name, pin, digest)
}
