package contenttree

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	gitlinkMode = "160000"
	symlinkMode = "120000"
	execMode    = "100755"
	fileMode    = "100644"
)

const ownerExec = 0o100

const stageFields = 3

const recordFmt = "%s %s\t%s" + nul

type entry struct {
	path string
	mode string
	id   string
}

func (g Git) name(ctx context.Context, entries, kept []entry, copyTo string) (string, staged, error) {
	index, cleanup, err := tempIndex()
	if err != nil {
		return "", staged{}, err
	}
	defer cleanup()
	var records bytes.Buffer
	st, err := g.records(ctx, &records, entries, kept, copyTo)
	if err != nil {
		return "", staged{}, err
	}
	if err := g.writeIndex(ctx, index, records.Bytes()); err != nil {
		return "", staged{}, err
	}
	res, err := g.run(ctx, index, "write-tree")
	if err != nil {
		return "", staged{}, err
	}
	tree, err := objectID("write-tree", res.Stdout)
	return tree, st, err
}

func (g Git) records(ctx context.Context, records *bytes.Buffer, entries, kept []entry, copyTo string) (staged, error) {
	if err := g.restore(ctx, kept, copyTo); err != nil {
		return staged{}, err
	}
	st, err := g.stage(ctx, records, entries, copyTo)
	if err != nil {
		return staged{}, err
	}
	for _, e := range kept {
		fmt.Fprintf(records, recordFmt, e.mode, e.id, e.path)
	}
	return st, nil
}

func (g Git) writeIndex(ctx context.Context, index string, records []byte) error {
	if len(records) == 0 {
		return nil
	}
	cmd := g.command(index, "update-index", flagZ, "--index-info")
	cmd.Stdin = bytes.NewReader(records)
	_, err := g.check(ctx, cmd)
	return err
}

func (g Git) list(ctx context.Context) (entries, kept []entry, err error) {
	cmd := g.command("", cmdLsFiles, flagZ, "--stage")
	cmd.OutputCap = listCap
	staged, err := g.check(ctx, cmd)
	if err != nil {
		return nil, nil, err
	}
	all, err := parseStage(staged.Stdout)
	if err != nil {
		return nil, nil, err
	}
	kept = slices.DeleteFunc(slices.Clone(all), func(e entry) bool { return !isExcluded(e.path) || e.mode == gitlinkMode })
	return slices.DeleteFunc(all, func(e entry) bool { return isExcluded(e.path) }), kept, nil
}

func (g Git) leftOut(ctx context.Context) (untracked, ignored []string) {
	untracked = g.paths(ctx, cmdLsFiles, flagZ, "--others", "--exclude-standard")
	for _, path := range g.paths(ctx, cmdLsFiles, flagZ, "--others", "--ignored", "--exclude-standard", "--directory") {
		top, _, _ := strings.Cut(strings.TrimSuffix(path, "/"), "/")
		if top != config.VerdictDir && !slices.Contains(ignored, top) {
			ignored = append(ignored, top)
		}
	}
	return slices.DeleteFunc(untracked, isExcluded), ignored
}

func (g Git) paths(ctx context.Context, args ...string) []string {
	cmd := g.command("", args...)
	cmd.OutputCap = listCap
	res, err := g.check(ctx, cmd)
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(splitNUL(res.Stdout), func(p string) bool { return p == "" })
}

func splitNUL(out string) []string {
	return strings.Split(strings.TrimSuffix(out, nul), nul)
}

func gitlinks(entries []entry) []string {
	var out []string
	for _, e := range entries {
		if e.mode == gitlinkMode {
			out = append(out, e.path)
		}
	}
	return out
}

func parseStage(out string) ([]entry, error) {
	var entries []entry
	for _, rec := range splitNUL(out) {
		if rec == "" {
			continue
		}
		e, err := parseStageRecord(rec)
		if err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return slices.CompactFunc(entries, func(a, b entry) bool { return a.path == b.path }), nil
}

func parseStageRecord(rec string) (entry, error) {
	meta, path, ok := strings.Cut(rec, "\t")
	fields := strings.Fields(meta)
	if !ok || len(fields) != stageFields || path == "" {
		return entry{}, jq.NewErrf("git ls-files printed %q, not an index entry", truncate(rec))
	}
	if _, err := objectID(cmdLsFiles, fields[1]); err != nil {
		return entry{}, err
	}
	return entry{path: path, mode: fields[0], id: fields[1]}, nil
}

// isExcluded reports a path under one of verdict's own state paths, its
// segments compared whatever their case: on a case-insensitive filesystem
// (APFS, NTFS) `.Verdict/state` is the same directory as `.verdict/state`.
func isExcluded(path string) bool {
	return slices.ContainsFunc(excluded, func(ex string) bool { return HasPathPrefixFold(path, ex) })
}

const segmentSep = "/"

// HasPathPrefixFold reports whether the slash-form path is prefix or lies
// below it, each segment compared case-insensitively.
func HasPathPrefixFold(path, prefix string) bool {
	parts, want := strings.Split(path, segmentSep), strings.Split(prefix, segmentSep)
	if len(parts) < len(want) {
		return false
	}
	for i, seg := range want {
		if !strings.EqualFold(parts[i], seg) {
			return false
		}
	}
	return true
}

type hashBatch struct {
	modes   map[string][2]string
	files   []string
	entries []entry
	index   []entry
}

func (b *hashBatch) add(file, mode string, e entry) {
	b.files = append(b.files, file)
	b.entries = append(b.entries, e)
	b.modes[file] = [2]string{mode, e.path}
}

func (g Git) stage(ctx context.Context, records *bytes.Buffer, entries []entry, copyTo string) (staged, error) {
	batch := hashBatch{modes: map[string][2]string{}, index: entries}
	for _, e := range entries {
		if err := g.stageEntry(ctx, records, &batch, e, copyTo); err != nil {
			return staged{}, err
		}
	}
	return g.hashFiles(ctx, records, &batch, copyTo)
}

func (g Git) stageEntry(ctx context.Context, records *bytes.Buffer, batch *hashBatch, e entry, copyTo string) error {
	if e.mode == gitlinkMode {
		fmt.Fprintf(records, recordFmt, e.mode, e.id, e.path)
		return makeDir(copyTo, e.path)
	}
	info, err := os.Lstat(g.path(e.path))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return jq.Sealed("inspect "+e.path, err)
	}
	mode, src, err := g.source(e, info, copyTo)
	if err != nil {
		return err
	}
	if mode == symlinkMode && src == "" {
		return g.stageLink(ctx, records, e.path)
	}
	if src != "" {
		batch.add(src, mode, e)
	}
	return nil
}

func (g Git) path(rel string) string {
	return filepath.Join(g.Root, filepath.FromSlash(rel))
}

func (g Git) source(e entry, info fs.FileInfo, copyTo string) (mode, src string, err error) {
	from := g.path(e.path)
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return symlinkMode, "", copyLinkTo(from, copyTo, e.path)
	case !info.Mode().IsRegular():
		return "", "", nil
	}
	mode = fileModeOf(e, info)
	if copyTo == "" {
		return mode, from, nil
	}
	to := filepath.Join(copyTo, filepath.FromSlash(e.path))
	return mode, to, copyFile(from, to, mode == execMode)
}

// fileModeOf is the index mode of a regular file. Windows has no exec bit
// and (without the privilege) no links, so there git keeps the recorded
// mode, and a link is a file holding its target.
func fileModeOf(e entry, info fs.FileInfo) string {
	switch {
	case runtime.GOOS == goosWindows && (e.mode == execMode || e.mode == symlinkMode):
		return e.mode
	case info.Mode()&ownerExec != 0:
		return execMode
	}
	return fileMode
}

func (g Git) stageLink(ctx context.Context, records *bytes.Buffer, path string) error {
	target, err := os.Readlink(g.path(path))
	if err != nil {
		return jq.Sealed("read link "+path, err)
	}
	id, err := g.hashStdin(ctx, strings.NewReader(target))
	if err != nil {
		return err
	}
	fmt.Fprintf(records, recordFmt, symlinkMode, id, path)
	return nil
}

func (g Git) restore(ctx context.Context, kept []entry, copyTo string) error {
	if copyTo == "" {
		return nil
	}
	for _, e := range kept {
		if err := g.restoreEntry(ctx, e, copyTo); err != nil {
			return err
		}
	}
	return nil
}

func (g Git) restoreEntry(ctx context.Context, e entry, copyTo string) error {
	to := filepath.Join(copyTo, filepath.FromSlash(e.path))
	if err := storepath.MkdirAll(filepath.Dir(to), dirPerm); err != nil {
		return jq.Sealed(opCreate+filepath.Dir(to), err)
	}
	file, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm(e.mode == execMode))
	if err != nil {
		return jq.Sealed(opCreate+to, err)
	}
	res, err := g.stream(ctx, g.command("", "cat-file", "blob", e.id), file)
	closed := file.Close()
	switch {
	case err != nil:
		return jq.Sealed("git cat-file", err)
	case res.ExitCode != 0:
		return jq.NewErrf("git cat-file exited %d: %s", res.ExitCode, reason(res))
	case closed != nil:
		return jq.Sealed("write "+to, closed)
	}
	return nil
}

func (g Git) hashFiles(ctx context.Context, records *bytes.Buffer, b *hashBatch, copyTo string) (staged, error) {
	if len(b.files) == 0 {
		return staged{}, nil
	}
	ids, st, err := g.batchIDs(ctx, b, copyTo)
	if err != nil {
		return staged{}, err
	}
	for _, file := range b.files {
		id, err := objectID(cmdHashObject, ids[file])
		if err != nil {
			return staged{}, err
		}
		fmt.Fprintf(records, recordFmt, b.modes[file][0], id, b.modes[file][1])
	}
	return st, nil
}

func (g Git) rawIDs(ctx context.Context, b *hashBatch) (map[string]string, error) {
	ids := make(map[string]string, len(b.files))
	lines := slices.DeleteFunc(slices.Clone(b.files), func(f string) bool { return strings.ContainsAny(f, "\n\r") })
	for _, file := range b.files {
		if strings.ContainsAny(file, "\n\r") {
			if err := g.hashOne(ctx, ids, file); err != nil {
				return nil, err
			}
		}
	}
	return ids, g.hashLines(ctx, ids, lines)
}

func (g Git) hashOne(ctx context.Context, ids map[string]string, file string) error {
	f, err := os.Open(file)
	if err != nil {
		return jq.Sealed("open "+file, err)
	}
	defer func() { _ = f.Close() }()
	id, err := g.hashStdin(ctx, f)
	if err != nil {
		return err
	}
	ids[file] = id
	return nil
}

func (g Git) hashLines(ctx context.Context, ids map[string]string, files []string) error {
	if len(files) == 0 {
		return nil
	}
	slashed := make([]string, len(files))
	for i, file := range files {
		slashed[i] = filepath.ToSlash(file)
	}
	cmd := g.command("", cmdHashObject, "-w", "--no-filters", "--stdin-paths")
	cmd.Stdin = strings.NewReader(strings.Join(slashed, "\n") + "\n")
	cmd.OutputCap = len(files)*(sha256Hex+1) + outputCap
	res, err := g.check(ctx, cmd)
	if err != nil {
		return err
	}
	out := strings.Fields(res.Stdout)
	if len(out) != len(files) {
		return jq.NewErrf("git hash-object printed %d ids for %d files", len(out), len(files))
	}
	for i, file := range files {
		id, err := objectID(cmdHashObject, out[i])
		if err != nil {
			return err
		}
		ids[file] = id
	}
	return nil
}

// Tracked reports whether any index path is rel or lies below it: rel holds
// content the tree names. The match ignores letter case, as check-ignore
// does under core.ignorecase: on a case-insensitive filesystem NODE_MODULES
// and node_modules are one directory, so a tracked path under either
// spelling counts. A listing too long to capture is tracked content all the
// same.
func (g Git) Tracked(ctx context.Context, rel string) (bool, error) {
	res, err := g.exec(ctx, cmdLsFiles, flagZ, "--", ":(icase,literal)"+rel)
	switch {
	case err != nil:
		return false, err
	case res.ExitCode != 0:
		return false, jq.NewErrf("git ls-files exited %d: %s", res.ExitCode, firstLine(res.Stderr))
	}
	return res.Stdout != "" || res.StdoutTruncated, nil
}

// Ignored reports whether the repository's exclude rules ignore rel.
func (g Git) Ignored(ctx context.Context, rel string) (bool, error) {
	res, err := g.exec(ctx, "check-ignore", "-q", "--", rel)
	switch {
	case err != nil:
		return false, err
	case res.ExitCode == 0:
		return true, nil
	case res.ExitCode == 1:
		return false, nil
	}
	return false, jq.NewErrf("git check-ignore exited %d: %s", res.ExitCode, firstLine(res.Stderr))
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}
