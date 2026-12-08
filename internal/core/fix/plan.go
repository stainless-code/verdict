// An editor applies fix.patch with its own edit, so verdict decides here what
// that edit may be: every path stays inside the checkout, every file is at the
// content the patch records, and nothing is ever applied by approximation.

package fixcore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/sig"
	"github.com/stainless-code/verdict/internal/storepath"
)

// The refusals of applying a fix patch.
const (
	CodeMissingFixPatch = "missing-fix-patch"
	CodePatchStale      = "patch-stale"
	CodePatchUnsafe     = "patch-unsafe"
)

// What a patched file needs done, and where it stands.
const (
	OpModify = "modify"
	OpCreate = "create"
	OpDelete = "delete"

	StateReady   = "ready"
	StateApplied = "applied"
	StateStale   = "stale"
)

const (
	// FixPatchFile is the patch's name inside a bundle.
	FixPatchFile = "fix.patch"

	maxPatchBytes  = 8 << 20
	maxPatchFiles  = 200
	maxTargetBytes = 4 << 20
	// maxPlanBytes bounds both sides of every file together, so a plan fits
	// one editor message.
	maxPlanBytes = 4 << 20

	minBlobID     = 7
	byteOrderMark = "\ufeff"
	modeRegular   = "100644"
	modeExec      = "100755"
	devNull       = "/dev/null"
	gitDir        = ".git"
	gitShortName  = "git~1"
	crlf          = "\r\n"
	lf            = "\n"
	slash         = "/"

	reasonChanged = "changed since the patch was made"
	reasonUnsaved = "has unsaved changes in the editor"
	reasonUnread  = "is open in the editor and too large to compare"

	codeCorruptStore = "corrupt-store"
)

// Buffer is an editor's open copy of a file, its fields read together: URI and
// Version name the copy that held Text. Known is false when the editor surface
// does not hold its text.
type Buffer struct {
	URI     string
	Text    string
	Version int
	Known   bool
}

// PlannedFile is one file of a patch against the checkout as it is. Before and
// After are the file's text on each side of the patch, without a byte order
// mark, and are nil when the file is stale.
type PlannedFile struct {
	Before *string
	After  *string
	// Open is the editor's copy the file was checked against, nil when it is
	// not open. An edit names its version, never a later one.
	Open   *Buffer
	Path   string
	Op     string
	State  string
	Reason string
}

// Plan is a bundle's fix patch against the checkout.
type Plan struct {
	// SHA256 identifies the patch, so an apply can refuse one that was
	// rewritten after it was previewed.
	SHA256 string
	Files  []PlannedFile
}

// Stale is the first file that cannot take the patch, or nil.
func (p *Plan) Stale() *PlannedFile {
	for i := range p.Files {
		if p.Files[i].State != StateReady {
			return &p.Files[i]
		}
	}
	return nil
}

// Applied reports a checkout that already holds the whole patch.
func (p *Plan) Applied() bool {
	for i := range p.Files {
		if p.Files[i].State != StateApplied {
			return false
		}
	}
	return true
}

// patchedFile is one parsed file section.
type patchedFile struct {
	path   string
	op     string
	oldID  string
	newID  string
	blocks []hunks.Block
}

// PatchPaths lists the files a bundle's fix patch changes.
func PatchPaths(bundleDir string) ([]string, *core.RefusalError) {
	files, _, ref := readFixPatch(bundleDir)
	if ref != nil {
		return nil, ref
	}
	out := make([]string, len(files))
	for i := range files {
		out[i] = files[i].path
	}
	return out, nil
}

// PlanPatch reads a bundle's fix patch and checks it against the checkout at
// root. open reports the editor's buffers for a path, if any.
func PlanPatch(root, bundleDir string, open func(rel string) []Buffer) (*Plan, *core.RefusalError) {
	files, digest, ref := readFixPatch(bundleDir)
	if ref != nil {
		return nil, ref
	}
	tree, err := os.OpenRoot(root)
	if err != nil {
		return nil, refusePatch(CodePatchUnsafe, "cannot open %s: %v", root, err)
	}
	defer func() { _ = tree.Close() }()
	// git writes the patch's paths from the top of the checkout.
	if _, err := tree.Lstat(gitDir); err != nil {
		return nil, refusePatch("not-a-repo", "%s is not the top of a git checkout, which fix.patch's paths start from", root)
	}
	planned, ref := planFiles(tree, files, open)
	if ref != nil {
		return nil, ref
	}
	return &Plan{SHA256: digest, Files: planned}, nil
}

func planFiles(tree *os.Root, files []patchedFile, open func(string) []Buffer) ([]PlannedFile, *core.RefusalError) {
	out := make([]PlannedFile, 0, len(files))
	total := 0
	for i := range files {
		planned, ref := planFile(tree, &files[i], open(files[i].path))
		if ref != nil {
			return nil, ref
		}
		total += textLen(planned.Before) + textLen(planned.After)
		if total > maxPlanBytes {
			return nil, refusePatch(CodePatchUnsafe, "fix.patch changes more than %d bytes of files: apply it with git apply",
				maxPlanBytes)
		}
		out = append(out, *planned)
	}
	return out, nil
}

func textLen(s *string) int {
	if s == nil {
		return 0
	}
	return len(*s)
}

// CheckLocalPatch refuses a fix.patch the repository commits. A fix pass on
// this machine writes the file, so a tracked one arrived with the code under
// review. A git that cannot answer refuses too.
func CheckLocalPatch(ctx context.Context, root, bundleDir string) *core.RefusalError {
	res, err := (coreexec.Runner{OutputCap: coreexec.ReadOutputCap}).Run(ctx, &core.Command{
		Argv: gitcmd.Argv(root, "--icase-pathspecs", "ls-files", "-z", "--", config.VerdictDir),
		Env:  gitcmd.Env(nil),
	})
	if err != nil || res.ExitCode != 0 {
		return refusePatch(CodePatchUnsafe, "cannot tell whether git tracks %s", FixPatchFile)
	}
	name := path.Join(config.VerdictDir, "state", filepath.Base(bundleDir), FixPatchFile)
	for tracked := range strings.SplitSeq(res.Stdout, "\x00") {
		if strings.EqualFold(tracked, name) {
			return refusePatch(CodePatchUnsafe, "%s is committed in this repository: only a patch a local fix pass wrote is applied", name)
		}
	}
	return nil
}

// StalePatch refuses applying a patch whose base, bytes, or editor moved.
func StalePatch(message string) *core.RefusalError {
	return &core.RefusalError{Code: CodePatchStale, Message: core.Msgf("%s", message)}
}

func refusePatch(code, format string, args ...any) *core.RefusalError {
	return &core.RefusalError{Code: code, Message: core.Msgf(format, args...)}
}

func readFixPatch(bundleDir string) ([]patchedFile, string, *core.RefusalError) {
	name := filepath.Join(bundleDir, FixPatchFile)
	info, err := os.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, "", refusePatch(CodeMissingFixPatch, "no %s: a fix pass writes it when the worktree has changes", name)
	case err != nil:
		return nil, "", refusePatch(codeCorruptStore, "cannot read %s: %v", name, err)
	case !info.Mode().IsRegular():
		return nil, "", refusePatch("artifact-path-unsafe", "%s is not a regular file", name)
	case info.Size() > maxPatchBytes:
		return nil, "", refusePatch(CodePatchUnsafe, "%s is larger than %d bytes: apply it with git apply", name, maxPatchBytes)
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil, "", refusePatch(codeCorruptStore, "cannot read %s: %v", name, err)
	}
	files, ref := parsePatch(string(raw), runtime.GOOS == "windows")
	if ref != nil {
		return nil, "", ref
	}
	sum := sha256.Sum256(raw)
	return files, hex.EncodeToString(sum[:]), nil
}

func parsePatch(text string, windows bool) ([]patchedFile, *core.RefusalError) {
	preamble, sections := hunks.Sections(text)
	switch {
	case strings.TrimSpace(preamble) != "" || len(sections) == 0:
		return nil, refusePatch(codeCorruptStore, "fix.patch is not a git diff")
	case len(sections) > maxPatchFiles:
		return nil, refusePatch(CodePatchUnsafe, "fix.patch changes more than %d files: apply it with git apply", maxPatchFiles)
	}
	out := make([]patchedFile, 0, len(sections))
	seen := map[string]bool{}
	for _, section := range sections {
		file, ref := parseFilePatch(section, windows)
		if ref != nil {
			return nil, ref
		}
		key := aliasKey(file.path, windows)
		if seen[key] {
			return nil, refusePatch(CodePatchUnsafe, "fix.patch names %q twice", file.path)
		}
		seen[key] = true
		out = append(out, *file)
	}
	return out, nil
}

// filePatchHeader reads the lines between `diff --git` and the first hunk.
type filePatchHeader struct {
	oldLabel string
	newLabel string
	file     patchedFile
}

func parseFilePatch(section string, windows bool) (*patchedFile, *core.RefusalError) {
	first, rest, _ := strings.Cut(section, lf)
	name, ref := sectionPath(first, windows)
	if ref != nil {
		return nil, ref
	}
	head := &filePatchHeader{file: patchedFile{path: name, op: OpModify}}
	body, ref := head.readAll(rest)
	if ref != nil {
		return nil, ref
	}
	if ref := head.check(body); ref != nil {
		return nil, ref
	}
	if !body {
		return &head.file, nil
	}
	blocks, err := hunks.Blocks(section)
	if err != nil {
		return nil, refusePatch(codeCorruptStore, "fix.patch has a malformed hunk for %q: %v", name, err)
	}
	head.file.blocks = blocks
	return &head.file, nil
}

// sectionPath is the one file a `diff --git` line names.
func sectionPath(first string, windows bool) (string, *core.RefusalError) {
	if !strings.HasPrefix(first, "diff --git a/") && !strings.HasPrefix(first, `diff --git "a/`) {
		return "", refusePatch(CodePatchUnsafe, "fix.patch has a section without git's a/ and b/ prefixes")
	}
	oldPath, newPath := hunks.HeaderPaths(first)
	if oldPath != newPath {
		return "", refusePatch(CodePatchUnsafe, "fix.patch renames %q to %q: apply it with git apply", oldPath, newPath)
	}
	return newPath, safePatchPath(newPath, windows)
}

// readAll reads the header lines; body reports that a hunk follows them.
func (h *filePatchHeader) readAll(rest string) (body bool, ref *core.RefusalError) {
	for line := range strings.SplitSeq(rest, lf) {
		if strings.HasPrefix(line, "@@") {
			return true, nil
		}
		if ref := h.read(line); ref != nil {
			return false, ref
		}
	}
	return false, nil
}

// read takes one header line, refusing any change an editor's text edit
// cannot make.
func (h *filePatchHeader) read(line string) *core.RefusalError {
	switch {
	case line == "":
	case strings.HasPrefix(line, "index "):
		return h.readIndex(strings.TrimPrefix(line, "index "))
	case strings.HasPrefix(line, "--- "):
		h.oldLabel = diffLabel(strings.TrimPrefix(line, "--- "))
	case strings.HasPrefix(line, "+++ "):
		h.newLabel = diffLabel(strings.TrimPrefix(line, "+++ "))
	case line == "new file mode "+modeRegular:
		h.file.op = OpCreate
	case line == "deleted file mode "+modeRegular || line == "deleted file mode "+modeExec:
		h.file.op = OpDelete
	default:
		return h.unsupported("carries " + strconv.Quote(line))
	}
	return nil
}

func (h *filePatchHeader) readIndex(spec string) *core.RefusalError {
	ids, mode, _ := strings.Cut(spec, " ")
	if mode != "" && mode != modeRegular && mode != modeExec {
		return h.unsupported("is not a regular file")
	}
	oldID, newID, ok := strings.Cut(ids, "..")
	if !ok || !blobID(oldID) || !blobID(newID) {
		return h.unsupported("has no readable index line")
	}
	h.file.oldID, h.file.newID = oldID, newID
	return nil
}

// check requires the recorded base and the two file labels to agree with the
// header's path and operation.
func (h *filePatchHeader) check(body bool) *core.RefusalError {
	if h.file.oldID == "" {
		return h.unsupported("records no base content")
	}
	if body {
		return h.checkLabels()
	}
	// Only an empty file is created or deleted without a hunk.
	if h.file.op == OpModify || h.oldLabel != "" || h.newLabel != "" {
		return h.unsupported("changes no text")
	}
	return nil
}

func (h *filePatchHeader) checkLabels() *core.RefusalError {
	oldWant, newWant := "a/"+h.file.path, "b/"+h.file.path
	switch h.file.op {
	case OpCreate:
		oldWant = devNull
	case OpDelete:
		newWant = devNull
	}
	if h.oldLabel != oldWant || h.newLabel != newWant {
		return h.unsupported("names two different files")
	}
	return nil
}

func (h *filePatchHeader) unsupported(why string) *core.RefusalError {
	return refusePatch(CodePatchUnsafe, "fix.patch's change to %q %s: apply it with git apply", h.file.path, why)
}

// diffLabel is a `---` or `+++` name. git ends one that holds a space with a
// tab.
func diffLabel(label string) string {
	return hunks.UnquotePath(strings.TrimSuffix(label, "\t"))
}

func blobID(id string) bool {
	return len(id) >= minBlobID && strings.Trim(id, "0123456789abcdef") == ""
}

// safePatchPath refuses a path an editor must never write: one that leaves the
// checkout, reaches git's own directory under any spelling a filesystem folds
// onto it, or reaches verdict's run state, where a forged receipt would count.
func safePatchPath(rel string, windows bool) *core.RefusalError {
	if oddSpelling(rel, windows) || reservedPath(rel) {
		return refusePatch(CodePatchUnsafe, "fix.patch names %q, which is not a file an editor may write", rel)
	}
	return nil
}

// oddSpelling is a name that is not one plain relative path.
func oddSpelling(rel string, windows bool) bool {
	switch {
	case rel == "" || rel == "." || !utf8.ValidString(rel):
		return true
	case path.IsAbs(rel) || path.Clean(rel) != rel || strings.ContainsRune(rel, '\\'):
		return true
	case strings.ContainsFunc(rel, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }):
		return true
	}
	return windows && strings.ContainsRune(rel, ':')
}

func reservedPath(rel string) bool {
	var folded []string
	for part := range strings.SplitSeq(rel, slash) {
		name := foldName(part)
		if part == ".." || name == gitDir || name == gitShortName {
			return true
		}
		folded = append(folded, name)
	}
	return len(folded) > 1 && folded[0] == config.VerdictDir && folded[1] == "state"
}

// foldName is a path component with its case and its trailing dots and spaces
// folded away, as Windows reads it.
func foldName(part string) string { return strings.ToLower(strings.TrimRight(part, ". ")) }

// aliasKey is equal for two paths that may name one file. Case folds
// everywhere, since a volume of any platform may fold it.
func aliasKey(rel string, windows bool) string {
	if !windows {
		return strings.ToLower(rel)
	}
	parts := strings.Split(rel, slash)
	for i := range parts {
		parts[i] = foldName(parts[i])
	}
	return strings.Join(parts, slash)
}

// target is one file as the checkout holds it. text is nil when it is absent.
type target struct {
	text *string
}

// readTarget reads a patched file without following a link anywhere on its
// path: git never writes a patch through one.
func readTarget(tree *os.Root, rel string) (*target, *core.RefusalError) {
	parts := strings.Split(rel, slash)
	for i := range parts {
		sofar := strings.Join(parts[:i+1], slash)
		info, err := tree.Lstat(sofar)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return &target{}, nil
		case err != nil:
			return nil, refusePatch(CodePatchUnsafe, "cannot inspect %q: %v", sofar, err)
		case storepath.IsLink(info.Mode()):
			return nil, refusePatch(CodePatchUnsafe, "%q is a symlink: refusing to write through it", sofar)
		case i < len(parts)-1 && !info.IsDir():
			return nil, refusePatch(CodePatchUnsafe, "%q is not a directory", sofar)
		case i == len(parts)-1 && !info.Mode().IsRegular():
			return nil, refusePatch(CodePatchUnsafe, "%q is not a regular file", sofar)
		}
	}
	text, ref := readText(tree, rel)
	if ref != nil {
		return nil, ref
	}
	return &target{text: &text}, nil
}

func readText(tree *os.Root, rel string) (string, *core.RefusalError) {
	file, err := tree.Open(rel)
	if err != nil {
		return "", refusePatch(CodePatchUnsafe, "cannot read %q: %v", rel, err)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, maxTargetBytes+1))
	switch {
	case err != nil:
		return "", refusePatch(CodePatchUnsafe, "cannot read %q: %v", rel, err)
	case len(raw) > maxTargetBytes:
		return "", refusePatch(CodePatchUnsafe, "%q is larger than %d bytes: apply the patch with git apply", rel, maxTargetBytes)
	}
	text := string(raw)
	if !plainText(text) {
		return "", refusePatch(CodePatchUnsafe, "%q is not UTF-8 text: apply the patch with git apply", rel)
	}
	return text, nil
}

func plainText(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }

// editable refuses sides an editor cannot write byte for byte: its message is
// JSON, which rewrites what is not UTF-8, and it decides a byte order mark by
// the file it already holds.
func editable(file *patchedFile, before, after string) *core.RefusalError {
	switch {
	case !plainText(before) || !plainText(after):
		return refusePatch(CodePatchUnsafe, "%q is not UTF-8 text on both sides of fix.patch: apply the patch with git apply",
			file.path)
	case file.op == OpCreate && strings.HasPrefix(after, byteOrderMark):
		return refusePatch(CodePatchUnsafe, "fix.patch starts new file %q with a byte order mark: apply it with git apply",
			file.path)
	case file.op == OpModify && strings.HasPrefix(before, byteOrderMark) != strings.HasPrefix(after, byteOrderMark):
		return refusePatch(CodePatchUnsafe, "fix.patch changes the byte order mark of %q: apply it with git apply", file.path)
	}
	return nil
}

func planFile(tree *os.Root, file *patchedFile, buffers []Buffer) (*PlannedFile, *core.RefusalError) {
	found, ref := readTarget(tree, file.path)
	if ref != nil {
		return nil, ref
	}
	out := &PlannedFile{Path: file.path, Op: file.op}
	before, after, state, ref := sides(file, found)
	if ref != nil {
		return nil, ref
	}
	out.State = state
	if state == StateStale {
		out.Reason = reasonChanged
		return out, nil
	}
	if reason := bufferProblem(found, buffers); reason != "" {
		out.State, out.Reason = StateStale, reason
		return out, nil
	}
	if ref := editable(file, before, after); ref != nil {
		return nil, ref
	}
	if len(buffers) > 0 {
		out.Open = &buffers[0]
	}
	before = strings.TrimPrefix(before, byteOrderMark)
	after = strings.TrimPrefix(after, byteOrderMark)
	out.Before, out.After = &before, &after
	return out, nil
}

// bufferProblem refuses an open buffer that differs from the file: the edit
// lands in the buffer, so both must be what was checked.
func bufferProblem(found *target, buffers []Buffer) string {
	for _, b := range buffers {
		switch {
		case !b.Known:
			return reasonUnread
		case found.text == nil || b.Text != strings.TrimPrefix(*found.text, byteOrderMark):
			return reasonUnsaved
		}
	}
	return ""
}

// sides is the file's text before and after the patch and which of the two the
// checkout holds. The recorded blob ids decide it, and the rebuilt other side
// must hash to its recorded id.
func sides(file *patchedFile, found *target) (before, after, state string, ref *core.RefusalError) {
	if found.text == nil {
		return absentSides(file)
	}
	current, windows := storedForm(file, *found.text)
	switch {
	case isBlob(current, file.oldID):
		state, before = StateReady, current
		after, ref = rebuild(file, current, false)
	case isBlob(current, file.newID):
		state, after = StateApplied, current
		before, ref = rebuild(file, current, true)
	default:
		return "", "", StateStale, nil
	}
	if ref != nil {
		return "", "", "", ref
	}
	if windows {
		before, after = toCRLF(before), toCRLF(after)
	}
	return before, after, state, nil
}

// storedForm is the file as git stores it; windows reports that core.autocrlf
// left the checkout with CRLF where git holds LF.
func storedForm(file *patchedFile, current string) (string, bool) {
	if isBlob(current, file.oldID) || isBlob(current, file.newID) {
		return current, false
	}
	if stored, ok := fromCRLF(current); ok {
		return stored, true
	}
	return current, false
}

// absentSides plans a file the checkout does not hold.
func absentSides(file *patchedFile) (before, after, state string, ref *core.RefusalError) {
	switch file.op {
	case OpCreate:
		after, ref = rebuild(file, "", false)
		return "", after, StateReady, ref
	case OpDelete:
		before, ref = rebuild(file, "", true)
		return before, "", StateApplied, ref
	default:
		return "", "", StateStale, nil
	}
}

// rebuild applies the hunks to one side, exactly at the lines they name, and
// requires the result to be the other side's recorded content.
func rebuild(file *patchedFile, from string, reverse bool) (string, *core.RefusalError) {
	out, ok := replay(from, file.blocks, reverse)
	want := file.newID
	absent := file.op == OpDelete
	if reverse {
		want, absent = file.oldID, file.op == OpCreate
	}
	if ok && absent {
		ok = out == "" && zeroID(want)
	} else if ok {
		ok = isBlob(out, want)
	}
	if !ok {
		return "", refusePatch(codeCorruptStore, "fix.patch's hunks for %q do not produce the content it records", file.path)
	}
	return out, nil
}

// replay swaps each hunk's one side for the other at the stated line. Any
// line that differs fails it: nothing is searched for or fuzzed.
func replay(from string, blocks []hunks.Block, reverse bool) (string, bool) {
	lines := strings.SplitAfter(from, lf)
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	var out strings.Builder
	at := 0
	for i := range blocks {
		start, drop, add := blocks[i].OldStart, blocks[i].Old, blocks[i].New
		if reverse {
			start, drop, add = blocks[i].NewStart, blocks[i].New, blocks[i].Old
		}
		first := start - 1
		if first < at || first+len(drop) > len(lines) || !slices.Equal(lines[first:first+len(drop)], drop) {
			return "", false
		}
		out.WriteString(strings.Join(lines[at:first], ""))
		out.WriteString(strings.Join(add, ""))
		at = first + len(drop)
	}
	out.WriteString(strings.Join(lines[at:], ""))
	return out.String(), true
}

func zeroID(id string) bool { return strings.Trim(id, "0") == "" }

// isBlob reports whether content is the git blob id names, in either object
// format.
func isBlob(content, id string) bool {
	if zeroID(id) {
		return false
	}
	object := "blob " + strconv.Itoa(len(content)) + "\x00" + content
	sum := sha256.Sum256([]byte(object))
	return strings.HasPrefix(sig.Sum([]byte(object)), id) || strings.HasPrefix(hex.EncodeToString(sum[:]), id)
}

// fromCRLF is the LF form of a file whose every newline is a CRLF.
func fromCRLF(s string) (string, bool) {
	pairs := strings.Count(s, crlf)
	if pairs == 0 || pairs != strings.Count(s, lf) {
		return "", false
	}
	return strings.ReplaceAll(s, crlf, lf), true
}

func toCRLF(s string) string { return strings.ReplaceAll(s, lf, crlf) }
