package readcommon

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/reviewstate"
)

const (
	sourceFile    = "/source.json"
	bundledDiff   = "/full.diff"
	kindWorktree  = "worktree"
	kindScan      = "scan"
	kindStaged    = "staged"
	diffIdentity  = "diff:"
	stateIdentity = "state:"
	codeStale     = "coverage-stale"
)

const (
	keyKind    = "kind"
	keyBase    = "base_sha"
	keyContent = "content_tree"
	keyDiff    = "diff_sha256"
)

// UncommittedState names what a bundle of uncommitted work reviewed. No commit
// holds that state, so its name is a digest of all that fetch-local recorded:
// the base commit, the entries of [reviewstate.File], and the diff. A bundle of
// an older build is named by its diff alone. It is "" for any other bundle, and
// once full.diff is no longer that diff.
func UncommittedState(dir string) string {
	if !uncommitted(dir) {
		return ""
	}
	fetched := JSONStr(dir+sourceFile, keyDiff)
	if fetched == "" || fileSHA256(dir+bundledDiff) != fetched {
		return ""
	}
	if JSONStr(dir+sourceFile, reviewstate.SourceKey) == "" {
		return diffIdentity + fetched
	}
	sum := sha256.New()
	for _, key := range []string{keyKind, keyBase, reviewstate.SourceKey, keyContent, keyDiff} {
		_, _ = io.WriteString(sum, key+"="+JSONStr(dir+sourceFile, key)+"\n") //nolint:errcheck // a hash never fails
	}
	return stateIdentity + hex.EncodeToString(sum.Sum(nil))
}

func uncommitted(dir string) bool {
	kind := JSONStr(dir+sourceFile, keyKind)
	return (kind == kindWorktree || kind == kindScan) && JSONRaw(dir+sourceFile, "dirty") == strconv.FormatBool(true)
}

func fileSHA256(path string) string {
	file, err := noblock.OpenRegular(path)
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return ""
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// CheckLocalFresh refuses a review of uncommitted or staged work once the
// checkout holds content the review did not read. [reviewstate] has the rule.
func CheckLocalFresh(ctx context.Context, runner core.Commander, root, dir string) *core.RefusalError {
	return checkLocal(ctx, runner, root, dir, false)
}

// CheckLocalGate is CheckLocalFresh before a gate. It also refuses what was
// staged unread at the fetch already, because the next commit would take it.
func CheckLocalGate(ctx context.Context, runner core.Commander, root, dir string) *core.RefusalError {
	return checkLocal(ctx, runner, root, dir, true)
}

func checkLocal(ctx context.Context, runner core.Commander, root, dir string, gate bool) *core.RefusalError {
	c := checkout{runner: runner, root: root, dir: dir}
	staged := c.source(keyKind) == kindStaged
	if runner == nil && !uncommitted(dir) {
		// The editor and the dashboard read a bundle without git. Their gate says
		// that nothing was compared.
		return nil
	}
	if gate && IsLocalBundleDir(dir) && c.source(keyKind) == "" {
		return &core.RefusalError{Code: codeStale, Message: "the bundle's source.json cannot be read, so nothing says what was reviewed"}
	}
	why, instead := "", ""
	switch {
	case staged, uncommitted(dir) && c.source(keyHead) == "":
		why, instead = c.moved(ctx, reviewstate.Rule{Staged: staged, Gate: gate})
	case gate:
		why = c.commitsMoved(ctx)
	}
	if why == "" {
		return nil
	}
	return &core.RefusalError{Code: codeStale, Message: core.Msgf("%s; %sreview it again: %s", why, instead, c.fetchCommand())}
}

type checkout struct {
	runner    core.Commander
	root, dir string
}

// moved says why a review of uncommitted work does not count any more, and what
// else than another review would help.
func (c *checkout) moved(ctx context.Context, rule reviewstate.Rule) (why, instead string) {
	if c.runner == nil {
		return "the working tree cannot be read", ""
	}
	want, why := c.recorded()
	if why != "" {
		return why, ""
	}
	if c.source(keyKind) == kindScan {
		if why := ScanMoved(c.root, c.dir); why != "" {
			return why, ""
		}
	}
	base, err := c.base(ctx)
	if err != nil {
		return unreadable(err), ""
	}
	problems, err := c.git().Check(ctx, base, want, rule)
	if err != nil {
		return unreadable(err), ""
	}
	why, instead = inWords(want, problems)
	return cmp.Or(c.nothingShown(want, rule), why), instead
}

// nothingShown refuses a yes over an empty diff while the checkout has changes.
// Files that were withheld from the review have a list of their own.
func (c *checkout) nothingShown(want *reviewstate.State, rule reviewstate.Rule) string {
	changed := want.Changed(rule.Staged)
	info, err := os.Stat(c.dir + bundledDiff)
	if !rule.Gate || len(changed) == 0 || err == nil && info.Size() > 0 {
		return ""
	}
	if withheld, _ := jsonFieldAt(c.dir+"/excluded.json", "excluded"); len(jq.Elements(withheld)) > 0 {
		return ""
	}
	return "the diff of this review is empty, although " + core.FoldLine(changed[0]) + " had changed" + andMore(len(changed))
}

func (c *checkout) base(ctx context.Context) (string, error) {
	if base := c.source(keyBase); base != "" {
		return base, nil
	}
	return c.git().EmptyTree(ctx) //nolint:wrapcheck // git's own words reach the refusal
}

func unreadable(err error) string {
	return "the checkout cannot be compared with the fetched review (" + core.FoldLine(err.Error()) + ")"
}

func (c *checkout) recorded() (want *reviewstate.State, why string) {
	digest := JSONStr(c.dir+sourceFile, reviewstate.SourceKey)
	if digest == "" {
		return nil, whyOldBundle
	}
	raw, err := noblock.ReadFile(c.dir + "/" + reviewstate.File)
	if err != nil || hashOf(raw) != digest {
		return nil, reviewstate.File + " is not the one fetch-local wrote"
	}
	want = &reviewstate.State{}
	if err := json.Unmarshal(raw, want); err != nil {
		return nil, reviewstate.File + " cannot be read"
	}
	return want, ""
}

func hashOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func inWords(want *reviewstate.State, problems []reviewstate.Problem) (why, instead string) {
	if len(problems) == 0 {
		return "", ""
	}
	paths := map[string]bool{}
	for _, problem := range problems {
		paths[problem.Path] = true
	}
	first, more := problems[0], andMore(len(paths))
	path, read := core.FoldLine(first.Path), want.Reviewed[first.Path] != ""
	switch {
	case first.Lost:
		return "the index no longer holds " + path + " as this review read it" + more, ""
	case first.Place == reviewstate.Worktree && read:
		return path + " in the working tree is not as this review read it" + more, ""
	case first.Place == reviewstate.Worktree:
		return path + " changed in the working tree after the fetch, and this review did not read it" + more, ""
	case first.Place == reviewstate.Index && read:
		return "the index holds " + path + " in a version this review did not read" + more, "stage the reviewed one, or "
	case first.Place == reviewstate.Index:
		return "the index holds " + path + ", which this review did not read" + more, "unstage it, or "
	case read:
		return first.Place + " holds " + path + " in a version this review did not read" + more, ""
	}
	return first.Place + " changes " + path + ", which this review did not read" + more, ""
}

// ScanMoved compares the text of every file a scan in dir read, byte for byte,
// and says which one root holds differently. "" is none.
func ScanMoved(root, dir string) string {
	diff, err := noblock.ReadFile(dir + bundledDiff)
	if err != nil {
		return "the scan's full.diff cannot be read"
	}
	tree, err := os.OpenRoot(root)
	if err != nil {
		return "the scanned checkout cannot be opened"
	}
	defer func() { _ = tree.Close() }()
	_, sections := hunks.Sections(string(diff))
	for _, section := range sections {
		if path, text, shown := scannedText(section); shown && !holds(tree, path, text) {
			return core.FoldLine(path) + " no longer matches the fetched scan"
		}
	}
	return ""
}

// scannedText is the path and whole text of one scanned file, which a scan
// writes as a single added hunk. A binary file has no text in the diff.
func scannedText(section string) (path, text string, shown bool) {
	const newline = "\n"
	header, body, _ := strings.Cut(section, newline)
	_, path = hunks.HeaderPaths(header)
	_, hunk, added := strings.Cut(body, "\n@@ ")
	if !added {
		return path, "", !hunks.Binary(body)
	}
	_, lines, _ := strings.Cut(hunk, newline)
	var out strings.Builder
	for line := range strings.Lines(lines) {
		if strings.HasPrefix(line, `\`) {
			return path, strings.TrimSuffix(out.String(), newline), true
		}
		out.WriteString(strings.TrimPrefix(line, "+"))
	}
	return path, out.String(), true
}

func holds(tree *os.Root, path, text string) bool {
	file, err := OpenRegularNoSymlinkIn(tree, path)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, int64(len(text))+1))
	return err == nil && string(raw) == text
}
