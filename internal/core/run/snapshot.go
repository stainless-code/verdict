package run

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/journal"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storelock"
	"github.com/stainless-code/verdict/internal/storepath"
)

// snapshotAbsent is the digest a name that does not exist at all is recorded
// under, so a file appearing later still reads as a change.
const snapshotAbsent = "absent"

// verificationDir is the phase directory the plan, the verdicts, and every
// reader of a captured execution resolve by name.
const verificationDir = "verification"

// budgetPath is the spend receipt the launcher writes beside the bundle: an
// output of the execution, never one of its inputs.
const budgetPath = "budget.json"

type executionSnapshot map[string]string

func captureSnapshot(dir string) (executionSnapshot, *core.RefusalError) {
	snapshot := executionSnapshot{}
	for _, name := range []string{
		"PR.json", "source.json", "full.diff", "hunks.tsv", "run.json",
		"context.txt", "procedure.md", "roles.txt", "toc.txt",
	} {
		digest, ref := snapshotFileDigest(dir, name)
		if ref != nil {
			return nil, ref
		}
		snapshot[name] = digest
	}

	if ref := snapshot.bindInputs(dir); ref != nil {
		return nil, ref
	}
	return snapshot, nil
}

func (snapshot executionSnapshot) check(dir string) *core.RefusalError {
	if ref := snapshot.checkInputInventory(dir); ref != nil {
		return ref
	}
	for name, hash := range snapshot {
		digest, ref := snapshotFileDigest(dir, name)
		if ref != nil {
			return ref
		}
		if digest != hash {
			return &core.RefusalError{Code: codeStaleArtifact, Message: core.Msgf("execution snapshot changed: %s", name)}
		}
	}
	return nil
}

// phaseDirectory resolves one phase directory. A run that starts its own
// execution needs a fresh directory, so a surviving one refuses rather than
// mixing two executions' bytes. A resumed run continues in the directory the
// interrupted execution left, because its pinned inputs and any artifact it
// already bound must stay where the recorded manifest names them.
func phaseDirectory(dir, name string, reuse bool) (string, *core.RefusalError) {
	path := filepath.Join(dir, name)
	err := storepath.Mkdir(path, roundsDirMode)
	if err == nil {
		return path, nil
	}
	if reuse && errors.Is(err, fs.ErrExist) {
		if info, statErr := os.Lstat(path); statErr == nil && info.Mode().IsDir() {
			return path, nil
		}
		return "", &core.RefusalError{
			Code:    codeRecordFailed,
			Message: core.Msgf("phase path is not a plain directory: %s", name),
		}
	}
	return "", &core.RefusalError{Code: codeRecordFailed, Message: core.Msgf("cannot create fresh phase directory: %s", name)}
}

func writeCoordinator(dir, name string, value any) *core.RefusalError {
	if err := atomic.WriteFileMode(filepath.Join(dir, name), coordinatorBytes(value), roundEvidenceMode); err != nil {
		return &core.RefusalError{Code: codeRecordFailed, Message: core.Msgf("cannot write execution artifact: %s", name)}
	}
	return nil
}

func coordinatorBytes(value any) []byte { return []byte(jq.PrettyOrdered(value) + "\n") }

// snapshotFileDigest streams one snapshot file's digest. The checkpoint covers
// every artifact the snapshot names, including a finder's auxiliary files,
// which carry no size ceiling: only the digest is needed, so the file is never
// loaded whole. The leaf is confined to the bundle and refused when it is not a
// regular file, so a swapped symlink cannot make the checkpoint hash a file
// outside the bundle.
func snapshotFileDigest(dir, name string) (string, *core.RefusalError) {
	file, ref := openSnapshot(dir, name)
	if ref != nil {
		return "", ref
	}
	if file == nil {
		return snapshotAbsent, nil
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", snapshotUnreadable(name)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// openSnapshot opens one snapshot file below the bundle dir. A nil file and a
// nil refusal mean it is absent.
func openSnapshot(dir, name string) (*os.File, *core.RefusalError) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		// A bundle directory linked to nothing is not an absent one.
		if _, lerr := os.Lstat(dir); errors.Is(lerr, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, snapshotUnsafe(name)
	}
	if err != nil {
		return nil, snapshotUnreadable(name)
	}
	defer func() { _ = root.Close() }()
	return openSnapshotLeaf(root, name)
}

// openSnapshotLeaf opens a bound leaf without following it. A nil file and a
// nil refusal mean the leaf is absent, which the checkpoint records as such.
func openSnapshotLeaf(root *os.Root, name string) (*os.File, *core.RefusalError) {
	leaf := filepath.ToSlash(name)
	if before, err := root.Lstat(leaf); err == nil && !before.Mode().IsRegular() {
		return nil, snapshotUnsafe(name)
	}
	file, err := readcommon.OpenNoFollowIn(root, leaf)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case errors.Is(err, readcommon.ErrSymlinkPath):
		return nil, snapshotUnsafe(name)
	case err != nil:
		return nil, snapshotUnreadable(name)
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, snapshotUnsafe(name)
	}
	return file, nil
}

func snapshotUnsafe(name string) *core.RefusalError {
	return &core.RefusalError{Code: codeStaleArtifact, Message: core.Msgf("snapshot file is unsafe: %s", name)}
}

func snapshotUnreadable(name string) *core.RefusalError {
	return &core.RefusalError{Code: codeMissingBundle, Message: core.Msgf("snapshot file unreadable: %s", name)}
}

// snapshotBytes reads one snapshot file whole for a consumer that needs its
// contents, never for a digest.
func snapshotBytes(dir, name string) ([]byte, *core.RefusalError) {
	file, ref := openSnapshot(dir, name)
	if ref != nil || file == nil {
		return nil, ref
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(file)
	if err != nil {
		return nil, snapshotUnreadable(name)
	}
	return raw, nil
}

func (snapshot executionSnapshot) bind(dir string, names ...string) *core.RefusalError {
	for _, name := range names {
		digest, ref := snapshotFileDigest(dir, name)
		if ref != nil {
			return ref
		}
		snapshot[portableKey(name)] = digest
	}
	return nil
}

func outputNamespace(name string) bool {
	first, _, _ := strings.Cut(filepath.ToSlash(name), "/")
	return strings.HasPrefix(first, "x-") || first == verificationDir || first == launcherFile ||
		first == reviewFile || first == budgetPath || strings.HasPrefix(first, ".run")
}

// portableKey spells one bundle-relative artifact the way the launcher record
// and every reader of it spell it: with forward slashes, whatever separator the
// platform builds a path with. A Windows bundle therefore binds
// "x-finder-1/review.json", which the forward-slash lookup finds.
func portableKey(name string) string { return filepath.ToSlash(name) }

// bindInputs records the digest of every pinned input the bundle carries. The
// walk skips an output namespace at its own depth instead of descending into it
// and filtering afterwards: the sibling phase directories hold artifacts a
// parallel phase is writing right now, and reading them would appear as drift
// (and, on Windows, as a sharing violation) rather than as progress.
func (snapshot executionSnapshot) bindInputs(dir string) *core.RefusalError {
	found := &inputWalk{snapshot: snapshot, dir: dir}
	if err := filepath.WalkDir(dir, found.visit); err != nil {
		if found.refused != nil {
			return found.refused
		}
		return &core.RefusalError{Code: codeStaleArtifact, Message: "cannot snapshot evidence inventory"}
	}
	return nil
}

// inputWalk accumulates the pinned inputs of one bundle walk. It reports the
// first refusal through the field, because the walk callback can only carry an
// error of its own.
type inputWalk struct {
	refused  *core.RefusalError
	snapshot executionSnapshot
	dir      string
}

func (w *inputWalk) visit(path string, entry fs.DirEntry, walkErr error) error {
	if walkErr != nil {
		if errors.Is(walkErr, fs.ErrNotExist) {
			return nil
		}
		return walkErr
	}
	rel, err := filepath.Rel(w.dir, path)
	if err != nil {
		return jq.Sealed("evidence inventory", err)
	}
	if rel == "." {
		return nil
	}
	if outputNamespace(rel) {
		return skipOutputNamespace(entry)
	}
	if !w.pinnable(entry) {
		return nil
	}
	return w.bind(rel)
}

// skipOutputNamespace keeps the walk out of a directory no input lives in,
// rather than hashing it and filtering afterwards.
func skipOutputNamespace(entry fs.DirEntry) error {
	if entry.IsDir() {
		return filepath.SkipDir
	}
	return nil
}

func (w *inputWalk) pinnable(entry fs.DirEntry) bool {
	return entry.Type().IsRegular() && !strings.HasSuffix(entry.Name(), storelock.LockSuffix)
}

func (w *inputWalk) bind(rel string) error {
	digest, ref := snapshotFileDigest(w.dir, rel)
	if ref != nil {
		w.refused = ref
		return jq.Sealed("evidence inventory", ref)
	}
	if digest != snapshotAbsent {
		w.snapshot[portableKey(rel)] = digest
	}
	return nil
}

func (snapshot executionSnapshot) bindPhase(dir, name string) *core.RefusalError {
	files, err := journal.Sweep(filepath.Join(dir, name))
	if err != nil {
		return &core.RefusalError{Code: codeRecordFailed, Message: "cannot bind phase artifacts"}
	}
	for _, file := range files.Files {
		snapshot[portableKey(filepath.Join(name, filepath.FromSlash(file.Path)))] = file.SHA256
	}
	return rejectPhaseLinks(filepath.Join(dir, name))
}

func rejectPhaseLinks(dir string) *core.RefusalError {
	err := filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return jq.Sealed("phase inventory", err)
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			return jq.NewErr("unsafe phase artifact")
		}
		return nil
	})
	if err != nil {
		return &core.RefusalError{Code: codeRecordFailed, Message: "phase contains an unsafe artifact"}
	}
	return nil
}

func (snapshot executionSnapshot) checkInputInventory(dir string) *core.RefusalError {
	current := executionSnapshot{}
	if ref := current.bindInputs(dir); ref != nil {
		return ref
	}
	for name := range current {
		if _, exists := snapshot[name]; !exists {
			return &core.RefusalError{Code: codeStaleArtifact, Message: "execution evidence inventory changed"}
		}
	}
	return nil
}
