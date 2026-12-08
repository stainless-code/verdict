package contenttree

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// ExportLimits bounds an export. A file over FileBytes is left out; an export
// over Files or TotalBytes fails, so it is never silently cut short.
type ExportLimits struct {
	FileBytes  int64
	TotalBytes int64
	Files      int
}

const (
	cmdLsTree  = "ls-tree"
	cmdCatFile = "cat-file"
	blobType   = "blob"
	// treeFields is `<mode> <type> <id>` and answerFields `<id> <type> <size>`.
	treeFields   = 3
	answerFields = 3
	newline      = "\n"
)

// exportEnv keeps an export to the objects as the repository holds them:
// no replace ref substitutes one, and a partial clone fetches none.
var exportEnv = []string{"GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1"}

// ExportedTree is the id of rev's tree as [Git.Export] reads objects: a
// replace ref names no other tree.
func (g Git) ExportedTree(ctx context.Context, rev string) (string, error) {
	cmd := g.command("", "rev-parse", "--verify", "-q", rev+"^{tree}")
	cmd.Env = append(cmd.Env, exportEnv...)
	res, err := g.check(ctx, cmd)
	if err != nil {
		return "", err
	}
	return objectID("rev-parse", res.Stdout)
}

// Export writes the files of the tree or commit rev under dest as plain files
// holding their blobs byte for byte. No checkout happens, so no filter,
// attribute or hook runs. Symbolic links, submodules, names that alias .git,
// verdict's own state, files over the size limit and paths keep rejects are
// left out. It returns the paths written, in order.
func (g Git) Export(ctx context.Context, rev, dest string, limits ExportLimits, keep func(path string) bool) ([]string, error) {
	entries, err := g.exportList(ctx, rev)
	if err != nil {
		return nil, err
	}
	entries = slices.DeleteFunc(entries, func(e entry) bool { return !exportable(e) || !keep(e.path) })
	entries, err = g.sized(ctx, entries, limits)
	if err != nil {
		return nil, err
	}
	return g.writeBlobs(ctx, entries, dest)
}

// Directories reports where the repository's content sits on disk: the top
// level of this checkout, and that, every other worktree and the shared git
// directory.
func (g Git) Directories(ctx context.Context) (top string, all []string, err error) {
	res, err := g.run(ctx, "", "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	if err != nil {
		return "", nil, err
	}
	lines := strings.Split(strings.TrimSuffix(res.Stdout, newline), newline)
	if len(lines) != 2 || !filepath.IsAbs(lines[0]) || !filepath.IsAbs(lines[1]) {
		return "", nil, jq.NewErrf("git rev-parse printed %q, not two directories", truncate(res.Stdout))
	}
	top = filepath.FromSlash(lines[0])
	list, err := g.run(ctx, "", cmdWorktree, "list", "--porcelain", flagZ)
	if err != nil {
		return "", nil, err
	}
	return top, withWorktrees([]string{top, filepath.FromSlash(lines[1])}, list.Stdout), nil
}

// withWorktrees adds every worktree `worktree list --porcelain -z` names that
// dirs lacks.
func withWorktrees(dirs []string, list string) []string {
	for _, field := range splitNUL(list) {
		path, ok := strings.CutPrefix(field, "worktree ")
		if ok && !slices.Contains(dirs, filepath.FromSlash(path)) {
			dirs = append(dirs, filepath.FromSlash(path))
		}
	}
	return dirs
}

// exportList lists the entries of rev.
func (g Git) exportList(ctx context.Context, rev string) ([]entry, error) {
	cmd := g.command("", cmdLsTree, "-r", flagZ, "--full-tree", rev, "--")
	cmd.OutputCap = listCap
	cmd.Env = append(cmd.Env, exportEnv...)
	res, err := g.check(ctx, cmd)
	if err != nil {
		return nil, err
	}
	return parseTree(res.Stdout)
}

// parseTree parses `ls-tree -r -z` records, "<mode> <type> <id>\t<path>".
func parseTree(out string) ([]entry, error) {
	var entries []entry
	for _, rec := range splitNUL(out) {
		if rec == "" {
			continue
		}
		e, blob, err := parseTreeRecord(rec)
		if err != nil {
			return nil, err
		}
		if blob {
			entries = append(entries, e)
		}
	}
	return entries, nil
}

// parseTreeRecord reads one record; blob is false for a submodule.
func parseTreeRecord(rec string) (e entry, blob bool, err error) {
	meta, path, ok := strings.Cut(rec, "\t")
	fields := strings.Fields(meta)
	if !ok || len(fields) != treeFields || path == "" {
		return e, false, jq.NewErrf("git ls-tree printed %q, not a tree entry", truncate(rec))
	}
	if fields[1] != blobType {
		return e, false, nil
	}
	if _, err := objectID(cmdLsTree, fields[2]); err != nil {
		return e, false, err
	}
	return entry{path: path, mode: fields[0], id: fields[2]}, true, nil
}

// exportable reports an entry the export may write: a regular file whose path
// stays inside the destination.
func exportable(e entry) bool {
	if !strings.HasPrefix(e.mode, "100") || isExcluded(e.path) || !filepath.IsLocal(filepath.FromSlash(e.path)) {
		return false
	}
	return !slices.ContainsFunc(strings.Split(e.path, segmentSep), func(name string) bool {
		return name == "" || name == "." || name == ".." || gitAlias(name, runtime.GOOS)
	})
}

// sized drops the entries over the per-file limit and refuses an export over
// the file or total limit.
func (g Git) sized(ctx context.Context, entries []entry, limits ExportLimits) ([]entry, error) {
	if len(entries) > limits.Files {
		return nil, jq.NewErrf("the content holds %d files, over the cap of %d", len(entries), limits.Files)
	}
	if len(entries) == 0 {
		return entries, nil
	}
	lines, err := g.batchCheck(ctx, entries)
	if err != nil {
		return nil, err
	}
	return withinSizes(entries, lines, limits)
}

// batchCheck asks git for each entry's object type and size, one line each.
func (g Git) batchCheck(ctx context.Context, entries []entry) ([]string, error) {
	cmd := g.command("", cmdCatFile, "--batch-check")
	cmd.OutputCap = listCap
	cmd.Env = append(cmd.Env, exportEnv...)
	cmd.Stdin = idLines(entries)
	res, err := g.check(ctx, cmd)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(res.Stdout, newline), newline)
	if len(lines) != len(entries) {
		return nil, jq.NewErrf("git cat-file answered %d of %d objects", len(lines), len(entries))
	}
	return lines, nil
}

func withinSizes(entries []entry, lines []string, limits ExportLimits) ([]entry, error) {
	kept := entries[:0]
	var total int64
	for i, line := range lines {
		size, err := blobSize(line, entries[i])
		if err != nil {
			return nil, err
		}
		if size > limits.FileBytes {
			continue
		}
		if total += size; total > limits.TotalBytes {
			return nil, jq.NewErrf("the content is over the cap of %d bytes", limits.TotalBytes)
		}
		kept = append(kept, entries[i])
	}
	return kept, nil
}

func idLines(entries []entry) io.Reader {
	var ids bytes.Buffer
	for _, e := range entries {
		ids.WriteString(e.id + newline)
	}
	return &ids
}

// blobSize reads one `<id> blob <size>` line. An object the repository does
// not hold answers `<id> missing`.
func blobSize(line string, e entry) (int64, error) {
	fields := strings.Fields(line)
	if len(fields) != answerFields || fields[0] != e.id || fields[1] != blobType {
		return 0, jq.NewErrf("the object for %q is not in the local repository: %q", e.path, truncate(line))
	}
	size, err := strconv.ParseInt(fields[2], decimal, int64Bits)
	if err != nil || size < 0 {
		return 0, jq.NewErrf("git cat-file printed %q, not a size", truncate(line))
	}
	return size, nil
}

// writeBlobs streams every entry's blob into its file.
func (g Git) writeBlobs(ctx context.Context, entries []entry, dest string) ([]string, error) {
	if len(entries) == 0 {
		return []string{}, nil
	}
	cmd := g.command("", cmdCatFile, "--batch")
	cmd.Env = append(cmd.Env, exportEnv...)
	cmd.Stdin = idLines(entries)
	reader, writer := io.Pipe()
	var written []string
	parsed := make(chan error, 1)
	go func() {
		var err error
		written, err = unpack(bufio.NewReader(reader), entries, dest)
		// A failed unpack fails git's next write instead of stalling it.
		reader.CloseWithError(errors.Join(err, io.ErrClosedPipe))
		parsed <- err
	}()
	res, err := g.stream(ctx, cmd, writer)
	_ = writer.Close() // a pipe writer's close never fails
	if perr := <-parsed; perr != nil {
		return nil, perr
	}
	switch {
	case err != nil:
		return nil, jq.Sealed("git cat-file", err)
	case res.ExitCode != 0:
		return nil, jq.NewErrf("git cat-file exited %d: %s", res.ExitCode, reason(res))
	}
	return written, nil
}

// unpack reads one `cat-file --batch` answer per entry. A path the filesystem
// cannot hold beside an earlier one (case folding) is left out.
func unpack(r *bufio.Reader, entries []entry, dest string) ([]string, error) {
	written := make([]string, 0, len(entries))
	for _, e := range entries {
		ok, err := unpackNext(r, e, dest)
		if err != nil {
			return nil, err
		}
		if ok {
			written = append(written, e.path)
		}
	}
	return written, nil
}

// unpackNext reads e's answer: a header line, the blob and a newline.
func unpackNext(r *bufio.Reader, e entry, dest string) (bool, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return false, jq.Sealed("read git cat-file", err)
	}
	size, err := blobSize(strings.TrimSuffix(line, newline), e)
	if err != nil {
		return false, err
	}
	ok, err := unpackOne(r, size, e, dest)
	if err != nil {
		return false, err
	}
	if _, err := r.Discard(1); err != nil {
		return false, jq.Sealed("read git cat-file", err)
	}
	return ok, nil
}

// unpackOne writes the next size bytes as e's file, false when the path is
// taken and the bytes were skipped.
func unpackOne(r *bufio.Reader, size int64, e entry, dest string) (bool, error) {
	body := io.LimitReader(r, size)
	file, err := createExported(filepath.Join(dest, filepath.FromSlash(e.path)), e.mode)
	if taken(err) {
		if _, derr := io.Copy(io.Discard, body); derr != nil {
			return false, jq.Sealed("read git cat-file", derr)
		}
		return false, nil
	}
	if err != nil {
		return false, jq.Sealed(opCreate+e.path, err)
	}
	n, err := io.Copy(file, body)
	if err = errors.Join(err, file.Close()); err != nil {
		return false, jq.Sealed("write "+e.path, err)
	}
	if n != size {
		return false, jq.NewErrf("git cat-file cut %q short", e.path)
	}
	return true, nil
}

// taken reports a path an earlier file already answers to: the same name, or
// a file where a directory is needed.
func taken(err error) bool {
	return errors.Is(err, fs.ErrExist) || errors.Is(err, syscall.ENOTDIR)
}

// createExported creates the new file at to. Its errors are returned as they
// are, for [taken] to read.
func createExported(to, mode string) (*os.File, error) {
	if err := storepath.MkdirAll(filepath.Dir(to), dirPerm); err != nil {
		return nil, err //nolint:wrapcheck // the caller names the file
	}
	return os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm(mode == execMode)) //nolint:wrapcheck // as above
}
