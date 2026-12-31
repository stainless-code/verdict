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

const snapshotAbsent = "absent"

const verificationDir = "verification"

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

func openSnapshot(dir, name string) (*os.File, *core.RefusalError) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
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
		first == reviewFile || first == readcommon.UnfinishedFile || first == budgetPath || strings.HasPrefix(first, ".run")
}

func portableKey(name string) string { return filepath.ToSlash(name) }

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
