package fetchcore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const modeScan = "scan"

const codeBadScan = "bad-scan"

const (
	// scanSniffBytes is git's binary sniff window: a NUL in the first 8000
	// bytes marks the file binary and only its marker line is emitted.
	scanSniffBytes       = 8000
	scanProjectedPerFile = 128
	scanByteFactor       = 2
	scanPathByteFactor   = 12
	scanQuoteLow         = 0x20
	scanQuoteHigh        = 0x7f
	// scanUnbornOID is git's `status --porcelain=v2 --branch` marker for a
	// branch that holds no commit yet: the only positive proof of an unborn
	// HEAD, as opposed to a read that failed for another reason.
	scanUnbornOID       = "# branch.oid (initial)"
	scanRootName        = "."
	scanParentName      = ".."
	scanHeaderFormat    = "diff --git %s %s\n"
	scanModeLine        = "new file mode 100644\n"
	scanNullSide        = "--- /dev/null\n"
	scanNewSidePrefix   = "+++ "
	scanHunkFormat      = "@@ -0,0 +1,%d @@\n"
	scanNoNewlineMarker = "\\ No newline at end of file\n"
	scanBinaryFormat    = "Binary files /dev/null and %s differ\n"
	scanSideAdd         = "a/"
	scanSideDelete      = "b/"
	scanNumstatBinary   = "-\t-\t"
	scanNumstatText     = "\t0\t"
)

// linked worktree or a submodule carries `.git` as a regular file naming the
// real git directory, so a managed name is skipped whatever its mode.
var scanManagedDirs = map[string]bool{".git": true, ".verdict": true}

type scanFile struct {
	rel  string
	size int64
}

type scanTarget struct {
	info fs.FileInfo
	rel  string
}

type scanSkips struct {
	symlinks        int
	special         int
	unrepresentable int
}

type scanCollector struct {
	seen      map[string]bool
	files     []scanFile
	skips     scanSkips
	projected int64
}

func localScan(ctx context.Context, r *session, req *LocalRequest, f *LocalFlags) (string, string, string, *core.RefusalError) {
	root, ref := scanRoot(req)
	if ref != nil {
		return "", "", "", ref
	}
	files, skips, ref := collectScanFiles(ctx, root, f.Scan)
	if ref != nil {
		return "", "", "", ref
	}
	scanWarnings(r, f.Scan, files, skips)
	raw, listed, numstat, ref := scanDiff(ctx, root, files)
	if ref != nil {
		return "", "", "", ref
	}
	if err := ctx.Err(); err != nil {
		return "", "", "", &core.RefusalError{Code: codeCanceled, Message: msgCanceledFetch}
	}
	return raw, listed, numstat, nil
}

func scanWarnings(r *session, operands []string, files []scanFile, skips scanSkips) {
	fmt.Fprint(r.Human, core.Msgf("scan: %d file(s) from %s\n", len(files), strings.Join(operands, spaceSep)))
	if skips.symlinks > 0 {
		r.Warn(fmt.Sprintf("scan skipped %d symlink(s) — a scan never follows a link", skips.symlinks))
	}
	if skips.special > 0 {
		r.Warn(fmt.Sprintf("scan skipped %d non-regular entr(y/ies) — only regular files are reviewed", skips.special))
	}
	if skips.unrepresentable > 0 {
		r.Warn(fmt.Sprintf("scan skipped %d path(s) carrying a tab or newline — a diff line cannot carry them", skips.unrepresentable))
	}
}

func scanRoot(req *LocalRequest) (string, *core.RefusalError) {
	root := req.RepoRootPath()
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", scanRefusal("could not resolve the repository root %s: %v", root, err)
	}
	physical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", scanRefusal("could not resolve the repository root %s: %v", abs, err)
	}
	return physical, nil
}

func collectScanFiles(ctx context.Context, root string, operands []string) ([]scanFile, scanSkips, *core.RefusalError) {
	c := &scanCollector{seen: map[string]bool{}}
	rootFS, err := os.OpenRoot(root)
	if err != nil {
		return nil, c.skips, scanRefusal("could not open the repository root %s: %v", root, err)
	}
	defer rootFS.Close()
	if ref := c.collectOperands(ctx, rootFS, root, operands); ref != nil {
		return nil, c.skips, ref
	}
	slices.SortFunc(c.files, func(a, b scanFile) int { return strings.Compare(a.rel, b.rel) })
	return c.files, c.skips, nil
}

func (c *scanCollector) collectOperands(
	ctx context.Context, rootFS *os.Root, root string, operands []string,
) *core.RefusalError {
	for _, operand := range operands {
		if err := ctx.Err(); err != nil {
			return &core.RefusalError{Code: codeCanceled, Message: msgCanceledFetch}
		}
		target, ref := resolveScanOperandIn(rootFS, root, operand)
		if ref != nil {
			return ref
		}
		if ref := c.collectTarget(ctx, rootFS, target); ref != nil {
			return ref
		}
	}
	return nil
}

func (c *scanCollector) collectTarget(ctx context.Context, rootFS *os.Root, target scanTarget) *core.RefusalError {
	if !target.info.IsDir() {
		return c.add(target.rel, target.info)
	}
	dir, err := readcommon.OpenDirectoryIn(rootFS, target.rel)
	if err != nil {
		return scanRefusal("could not open %s: %v", target.rel, err)
	}
	defer dir.Close()
	return c.walk(ctx, dir, target.rel)
}

func (c *scanCollector) walk(ctx context.Context, dir *os.Root, rel string) *core.RefusalError {
	entries, err := fs.ReadDir(dir.FS(), scanRootName)
	if err != nil {
		return scanRefusal("could not read %s: %v", scanDisplay(rel), err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return &core.RefusalError{Code: codeCanceled, Message: msgCanceledFetch}
		}
		if ref := c.walkEntry(ctx, dir, rel, entry); ref != nil {
			return ref
		}
	}
	return nil
}

func (c *scanCollector) walkEntry(ctx context.Context, dir *os.Root, rel string, entry fs.DirEntry) *core.RefusalError {
	name := entry.Name()
	child := scanJoin(rel, name)
	if _, managed := scanManagedNameOf(dir, name); managed {
		return nil
	}
	if entry.IsDir() {
		next, err := readcommon.OpenDirectoryIn(dir, name)
		if err != nil {
			return scanRefusal("could not open %s: %v", child, err)
		}
		defer next.Close()
		return c.walk(ctx, next, child)
	}
	if entry.Type()&os.ModeSymlink != 0 {
		c.skips.symlinks++
		return nil
	}
	if !entry.Type().IsRegular() {
		c.skips.special++
		return nil
	}
	info, err := dir.Lstat(name)
	if err != nil {
		return scanRefusal("could not stat %s: %v", child, err)
	}
	return c.add(child, info)
}

func (c *scanCollector) add(rel string, info fs.FileInfo) *core.RefusalError {
	if strings.ContainsAny(rel, "\t\r\n") {
		c.skips.unrepresentable++
		return nil
	}
	if c.seen[rel] {
		return nil
	}
	if info.Size() < 0 || info.Size() > maxFetchRead {
		return scanRefusal("--scan %s is over the %d-byte diff read cap — narrow --scan to a subdirectory", rel, int64(maxFetchRead))
	}
	c.seen[rel] = true
	file := scanFile{rel: rel, size: info.Size()}
	c.files = append(c.files, file)
	c.projected += scanProjected(file)
	if c.projected > maxFetchRead {
		return scanRefusal("--scan exceeds the %d-byte diff read cap — narrow --scan to a subdirectory", int64(maxFetchRead))
	}
	return nil
}

func scanProjected(file scanFile) int64 {
	return scanByteFactor*file.size + scanPathByteFactor*int64(len(file.rel)) + scanProjectedPerFile
}

func resolveScanOperand(root, operand string) (scanTarget, *core.RefusalError) {
	rootFS, err := os.OpenRoot(root)
	if err != nil {
		return scanTarget{}, scanRefusal("could not open the repository root %s: %v", root, err)
	}
	defer rootFS.Close()
	return resolveScanOperandIn(rootFS, root, operand)
}

func resolveScanOperandIn(rootFS *os.Root, root, operand string) (scanTarget, *core.RefusalError) {
	if operand == "" || strings.ContainsRune(operand, 0) {
		return scanTarget{}, scanRefusal("--scan %q: an empty or control-character path is not reviewable", operand)
	}
	base, rest, ref := scanOperandComponents(root, operand)
	if ref != nil {
		return scanTarget{}, ref
	}
	chain := newScanChain(rootFS)
	defer chain.close()
	if ref := chain.walk(operand, base, false); ref != nil {
		return scanTarget{}, ref
	}
	if ref := chain.walk(operand, rest, true); ref != nil {
		return scanTarget{}, ref
	}
	return chain.target(operand)
}

func scanOperandComponents(root, operand string) ([]string, []string, *core.RefusalError) {
	if filepath.IsAbs(operand) {
		rest, ref := scanAbsoluteComponents(root, operand)
		return nil, rest, ref
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, nil, scanRefusal("--scan %s: could not resolve the working directory: %v", operand, err)
	}
	physical, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return nil, nil, scanRefusal("--scan %s: could not resolve the working directory: %v", operand, err)
	}
	rel, inside := scanRel(root, physical)
	if !inside {
		return nil, nil, scanRefusal("--scan %s resolves outside the repository root %s", operand, root)
	}
	_, rest := scanSplitPath(operand)
	return scanSplitRel(rel), rest, nil
}

func scanAbsoluteComponents(root, operand string) ([]string, *core.RefusalError) {
	volume, rest := scanSplitPath(operand)
	rootVolume, rootParts := scanSplitPath(root)
	if !strings.EqualFold(volume, rootVolume) || len(rest) < len(rootParts) {
		return nil, scanRefusal("--scan %s resolves outside the repository root %s", operand, root)
	}
	if ref := scanRootPrefixRefusal(operand, rest[:len(rootParts)], rootParts, root); ref != nil {
		return nil, ref
	}
	return rest[len(rootParts):], nil
}

func scanRootPrefixRefusal(operand string, prefix, rootParts []string, root string) *core.RefusalError {
	if slices.Equal(prefix, rootParts) {
		return nil
	}
	outside := scanRefusal("--scan %s resolves outside the repository root %s", operand, root)
	if !slices.EqualFunc(prefix, rootParts, strings.EqualFold) {
		return outside
	}
	volume := filepath.VolumeName(operand)
	spelled := volume + string(filepath.Separator) + strings.Join(prefix, string(filepath.Separator))
	spelledInfo, spelledErr := os.Stat(spelled)
	rootInfo, rootErr := os.Stat(root)
	if spelledErr != nil || rootErr != nil || !os.SameFile(spelledInfo, rootInfo) {
		return outside
	}
	return nil
}

func scanSplitPath(abs string) (string, []string) {
	volume := filepath.VolumeName(abs)
	rest := strings.TrimPrefix(filepath.ToSlash(abs[len(volume):]), pathSep)
	if rest == "" {
		return volume, nil
	}
	return volume, strings.Split(rest, pathSep)
}

func scanSplitRel(rel string) []string {
	if rel == "" {
		return nil
	}
	return strings.Split(rel, pathSep)
}

type scanChain struct {
	handles []*os.Root
	names   [][]string
	info    fs.FileInfo
	walked  []string
}

func newScanChain(rootFS *os.Root) *scanChain {
	return &scanChain{handles: []*os.Root{rootFS}, names: make([][]string, 1)}
}

func (ch *scanChain) close() {
	for _, handle := range ch.handles[1:] {
		_ = handle.Close()
	}
}

func (ch *scanChain) dir() *os.Root { return ch.handles[len(ch.handles)-1] }

func (ch *scanChain) walk(operand string, components []string, validated bool) *core.RefusalError {
	for i, part := range components {
		if ref := ch.step(operand, part, i == len(components)-1, validated); ref != nil {
			return ref
		}
	}
	return nil
}

func (ch *scanChain) step(operand, part string, last, validated bool) *core.RefusalError {
	switch part {
	case "", scanRootName:
		return nil
	case scanParentName:
		return ch.up(operand)
	default:
		return ch.down(operand, part, last, validated)
	}
}

func (ch *scanChain) up(operand string) *core.RefusalError {
	if len(ch.walked) == 0 {
		return scanRefusal("--scan %s resolves outside the repository root", operand)
	}
	if len(ch.handles) > 1 {
		_ = ch.handles[len(ch.handles)-1].Close()
		ch.handles = ch.handles[:len(ch.handles)-1]
	}
	ch.names = ch.names[:len(ch.handles)]
	ch.walked = ch.walked[:len(ch.walked)-1]
	ch.info = nil
	return nil
}

func (ch *scanChain) down(operand, name string, last, validated bool) *core.RefusalError {
	parent := ch.dir()
	if validated {
		if ref := scanManagedRefusal(parent, operand, name); ref != nil {
			return ref
		}
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return scanStatRefusal(operand, err)
	}
	if ref := scanEntryRefusal(operand, info, last); ref != nil {
		return ref
	}
	name = ch.storedName(parent, info, name)
	if info.IsDir() {
		return ch.descend(operand, name, info)
	}
	ch.walked = append(ch.walked, name)
	ch.info = info
	return nil
}

func (ch *scanChain) storedName(parent *os.Root, info fs.FileInfo, name string) string {
	depth := len(ch.handles) - 1
	if ch.names[depth] == nil {
		ch.names[depth] = scanEntryNames(parent)
	}
	return scanFoldedName(parent, ch.names[depth], info, name)
}

func scanFoldedName(parent *os.Root, names []string, info fs.FileInfo, name string) string {
	if slices.Contains(names, name) {
		return name
	}
	for _, candidate := range names {
		if !strings.EqualFold(candidate, name) {
			continue
		}
		aliasInfo, err := parent.Lstat(candidate)
		if err == nil && os.SameFile(aliasInfo, info) {
			return candidate
		}
	}
	return name
}

func scanEntryNames(dir *os.Root) []string {
	entries, err := fs.ReadDir(dir.FS(), scanRootName)
	if err != nil {
		return []string{}
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func scanStatRefusal(operand string, err error) *core.RefusalError {
	if errors.Is(err, fs.ErrNotExist) {
		return scanRefusal("--scan %s: no such path inside the repository", operand)
	}
	return scanRefusal("--scan %s: %v", operand, err)
}

func scanEntryRefusal(operand string, info fs.FileInfo, last bool) *core.RefusalError {
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return scanRefusal("--scan %s is a symlink — scan the real path inside the repository instead", operand)
	case info.IsDir(), info.Mode().IsRegular() && last:
		return nil
	case !info.Mode().IsRegular():
		return scanRefusal("--scan %s is not a regular file or directory", operand)
	default:
		return scanRefusal("--scan %s crosses a non-directory — scan the real path inside the repository instead", operand)
	}
}

func (ch *scanChain) descend(operand, name string, info fs.FileInfo) *core.RefusalError {
	next, err := readcommon.OpenDirectoryIn(ch.dir(), name)
	if err != nil {
		return scanRefusal("--scan %s crosses a symlink or a non-directory — scan the real path inside the repository instead", operand)
	}
	ch.handles = append(ch.handles, next)
	ch.names = append(ch.names, nil)
	ch.walked = append(ch.walked, name)
	ch.info = info
	return nil
}

func (ch *scanChain) target(operand string) (scanTarget, *core.RefusalError) {
	if managed, ok := scanManagedComponent(ch.walked); ok {
		return scanTarget{}, scanRefusal("--scan %s is inside %s, which a review never reads", operand, managed)
	}
	if ch.info == nil {
		info, err := ch.dir().Stat(scanRootName)
		if err != nil {
			return scanTarget{}, scanRefusal("--scan %s: %v", operand, err)
		}
		ch.info = info
	}
	rel := strings.Join(ch.walked, pathSep)
	if rel == "" {
		rel = scanRootName
	}
	return scanTarget{rel: rel, info: ch.info}, nil
}

func scanManagedComponent(parts []string) (string, bool) {
	for _, part := range parts {
		if scanManagedDirs[part] {
			return part, true
		}
	}
	return "", false
}

func scanManagedRefusal(dir *os.Root, operand, name string) *core.RefusalError {
	managed, ok := scanManagedNameOf(dir, name)
	if !ok {
		return nil
	}
	return scanRefusal("--scan %s is inside %s, which a review never reads", operand, managed)
}

func scanManagedNameOf(dir *os.Root, name string) (string, bool) {
	for managed := range scanManagedDirs {
		if name == managed {
			return managed, true
		}
		if strings.EqualFold(name, managed) && scanAliasesEntry(dir, name, managed) {
			return managed, true
		}
	}
	return "", false
}

func scanAliasesEntry(dir *os.Root, first, second string) bool {
	firstInfo, err := dir.Lstat(first)
	if err != nil {
		return false
	}
	secondInfo, err := dir.Lstat(second)
	if err != nil {
		return false
	}
	return os.SameFile(firstInfo, secondInfo)
}

func scanJoin(rel, name string) string {
	if rel == "" || rel == scanRootName {
		return name
	}
	return rel + pathSep + name
}

func scanDisplay(rel string) string {
	if rel == "" {
		return scanRootName
	}
	return rel
}

func scanRel(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil || filepath.IsAbs(rel) {
		return "", false
	}
	if rel == scanParentName || strings.HasPrefix(rel, scanParentName+string(filepath.Separator)) {
		return "", false
	}
	if rel == scanRootName {
		return "", true
	}
	return filepath.ToSlash(rel), true
}

func scanDiff(ctx context.Context, root string, files []scanFile) (string, string, string, *core.RefusalError) {
	rootFS, err := os.OpenRoot(root)
	if err != nil {
		return "", "", "", scanRefusal("could not open the repository root %s: %v", root, err)
	}
	defer rootFS.Close()
	var diff, listed, numstat strings.Builder
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return "", "", "", &core.RefusalError{Code: codeCanceled, Message: msgCanceledFetch}
		}
		content, ref := readScanFile(rootFS, file)
		if ref != nil {
			return "", "", "", ref
		}
		scanSection(&diff, &listed, &numstat, file, content)
	}
	return diff.String(), strings.TrimRight(listed.String(), newline), strings.TrimRight(numstat.String(), newline), nil
}

func scanSection(diff, listed, numstat *strings.Builder, file scanFile, content []byte) {
	addSide := scanGitPath(scanSideAdd, file.rel)
	deleteSide := scanGitPath(scanSideDelete, file.rel)
	fmt.Fprintf(diff, scanHeaderFormat, addSide, deleteSide)
	diff.WriteString(scanModeLine)
	listed.WriteString(file.rel + newline)
	if scanIsBinary(content) {
		fmt.Fprintf(diff, scanBinaryFormat, deleteSide)
		numstat.WriteString(scanNumstatBinary + file.rel + newline)
		return
	}
	lines := scanLineCount(content)
	if lines == 0 {
		numstat.WriteString("0" + scanNumstatText + file.rel + newline)
		return
	}
	diff.WriteString(scanNullSide)
	diff.WriteString(scanNewSidePrefix + deleteSide + newline)
	fmt.Fprintf(diff, scanHunkFormat, lines)
	scanAddedLines(diff, content)
	numstat.WriteString(strconv.Itoa(lines) + scanNumstatText + file.rel + newline)
}

func readScanFile(rootFS *os.Root, file scanFile) ([]byte, *core.RefusalError) {
	f, err := readcommon.OpenRegularNoSymlinkIn(rootFS, file.rel)
	if err != nil {
		return nil, scanReadRefusal(file.rel, err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, file.size+1))
	if err != nil {
		return nil, scanRefusal("--scan could not read %s: %v", file.rel, err)
	}
	if int64(len(raw)) > file.size {
		return nil, scanRefusal("--scan %s grew past the size the scan read — re-run the scan on a quiet tree", file.rel)
	}
	return raw, nil
}

func scanReadRefusal(rel string, err error) *core.RefusalError {
	if errors.Is(err, readcommon.ErrSymlinkPath) {
		return scanRefusal("--scan %s became a symlink or a non-regular file while it was read — re-run the scan on a quiet tree", rel)
	}
	return scanRefusal("--scan could not read %s: %v", rel, err)
}

func scanIsBinary(content []byte) bool {
	window := content
	if len(window) > scanSniffBytes {
		window = window[:scanSniffBytes]
	}
	return slices.Contains(window, 0)
}

func scanLineCount(content []byte) int {
	if len(content) == 0 {
		return 0
	}
	count := bytes.Count(content, []byte(newline))
	if content[len(content)-1] != '\n' {
		count++
	}
	return count
}

func scanAddedLines(out *strings.Builder, content []byte) {
	rest := content
	for len(rest) > 0 {
		end := bytes.IndexByte(rest, '\n')
		if end < 0 {
			out.WriteString("+")
			out.Write(rest)
			out.WriteString(newline)
			out.WriteString(scanNoNewlineMarker)
			return
		}
		out.WriteString("+")
		out.Write(rest[:end])
		out.WriteString(newline)
		rest = rest[end+1:]
	}
}

func scanGitPath(prefix, rel string) string {
	token := prefix + rel
	if !scanNeedsQuote(token) {
		return token
	}
	return scanQuote(token)
}

func scanNeedsQuote(token string) bool {
	for i := range len(token) {
		if scanQuoteByte(token[i]) {
			return true
		}
	}
	return false
}

var scanQuoteEscapes = map[byte]string{
	'"':  `\"`,
	'\\': `\\`,
	'\a': `\a`,
	'\b': `\b`,
	'\t': `\t`,
	'\n': `\n`,
	'\v': `\v`,
	'\f': `\f`,
	'\r': `\r`,
}

func scanQuoteByte(c byte) bool {
	return c == ' ' || c == '"' || c == '\\' || c < scanQuoteLow || c >= scanQuoteHigh
}

func scanQuote(token string) string {
	var out strings.Builder
	out.Grow(len(token) + 2)
	out.WriteString(dblQuote)
	for i := range len(token) {
		scanQuoteByteInto(&out, token[i])
	}
	out.WriteString(dblQuote)
	return out.String()
}

func scanQuoteByteInto(out *strings.Builder, c byte) {
	if escape, ok := scanQuoteEscapes[c]; ok {
		out.WriteString(escape)
		return
	}
	if c < scanQuoteLow || c >= scanQuoteHigh {
		fmt.Fprintf(out, "\\%03o", c)
		return
	}
	out.WriteByte(c)
}

func scanRefusal(format string, args ...any) *core.RefusalError {
	return &core.RefusalError{Code: codeBadScan, Message: core.Msgf(format, args...)}
}
