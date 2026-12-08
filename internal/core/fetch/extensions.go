package fetchcore

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	extensioncore "github.com/stainless-code/verdict/internal/core/extension"
	"github.com/stainless-code/verdict/internal/exclude"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/storepath"
)

// extensionEvidenceFile is the bundle's structured record of what the
// evidence extensions reported.
const extensionEvidenceFile = "extension-evidence.json"

const (
	evidenceFlagName  = "--evidence"
	extensionSource   = "extension:"
	suffixHunksTSV    = "/hunks.tsv"
	markdownExt       = ".md"
	hunkColumns       = 3
	hunkSideNew       = "NEW"
	viewMaxFiles      = 100_000
	viewMaxFileBytes  = 8 << 20
	viewMaxTotalBytes = 1 << 30
)

// extensionRun is the evidence extensions one fetch was asked to run, checked
// before anything is written.
type extensionRun struct {
	git  contenttree.Git
	host extensioncore.Host
	// rev is the tree or commit the view is exported from. Set once the bundle
	// knows what it reviews.
	rev    string
	listed []config.PersonalExtension
}

// extensionRequest is what the invocation asked for.
type extensionRequest struct {
	runner       core.Commander
	settingsPath string
	root         string
	names        []string
	environ      []string
}

// prepareExtensions resolves the requested extensions against the operator's
// allowlist and checks every pinned program, so an unlisted or changed one
// refuses before the bundle exists. Only names in the settings file run.
func prepareExtensions(ctx context.Context, ctx2 *fetchRunCtx, req *extensionRequest) error {
	names := slices.Sorted(slices.Values(req.names))
	names = slices.Compact(names)
	if len(names) == 0 {
		return nil
	}
	if ctx2.preview {
		return &core.RefusalError{Code: core.CodeBadFlags, Message: "--evidence runs a program and --preview runs none: pass one of them"}
	}
	run := &extensionRun{}
	var err error
	if run.listed, err = listedExtensions(req.settingsPath, names); err != nil {
		return err
	}
	if err := run.attach(ctx, ctx2, req); err != nil {
		return err
	}
	ctx2.extensions = run
	return nil
}

// listedExtensions resolves names against the settings file's allowlist.
func listedExtensions(settingsPath string, names []string) ([]config.PersonalExtension, error) {
	personal, ref := loadPersonalLayer(settingsPath)
	if ref != nil {
		return nil, ref
	}
	var listed []config.PersonalExtension
	for _, name := range names {
		ext, err := extensioncore.Find(personal.Extensions, name)
		if err != nil {
			return nil, err //nolint:wrapcheck // already a typed refusal
		}
		listed = append(listed, ext)
	}
	return listed, nil
}

// attach binds the run to the checkout and checks every pinned program.
func (run *extensionRun) attach(ctx context.Context, ctx2 *fetchRunCtx, req *extensionRequest) error {
	run.git = contenttree.Git{Cmdr: ctx2.runner.commander, Root: cmp.Or(req.root, "."), Env: envList(ctx2.env)}
	top, private, err := run.git.Directories(ctx)
	if err != nil {
		return extensioncore.ContentUnavailable(run.listed[0].Name, core.Msgf( //nolint:wrapcheck // a typed refusal
			"extensions read the reviewed content from a local checkout, and there is none here: %v", err))
	}
	run.host = extensioncore.Host{Commander: req.runner, Env: req.environ, Root: top, Deny: private}
	for i := range run.listed {
		if err := run.host.Check(&run.listed[i]); err != nil {
			return err //nolint:wrapcheck // already a typed refusal
		}
	}
	return nil
}

// prepareLocalExtensions is [prepareExtensions] for fetch-local. A scan
// reviews files outside any revision, so there is no content to export.
func prepareLocalExtensions(ctx context.Context, ctx2 *fetchRunCtx, req *LocalRequest) error {
	f := &req.Flags
	if len(f.Evidence) > 0 && len(f.Scan) > 0 {
		return &core.RefusalError{
			Code:    core.CodeBadFlags,
			Message: core.Msgf("%s reads a git revision or the index, and --scan reviews files: pass one of them", evidenceFlagName),
		}
	}
	return prepareExtensions(ctx, ctx2, &extensionRequest{
		names: f.Evidence, settingsPath: req.SettingsPath, root: localGitRoot(req, f), runner: req.ExtensionRunner,
		environ: req.ExtensionEnviron,
	})
}

// fullObjectID is a whole commit id, SHA-1 or SHA-256.
var fullObjectID = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// reviewsCommit points the view at a pull request's head commit. The host
// names it, so anything but a whole commit id, which a local ref could
// resolve to other content, names nothing.
func (c *fetchRunCtx) reviewsCommit(sha string) {
	if c.extensions != nil && fullObjectID.MatchString(sha) {
		c.extensions.rev = sha
	}
}

// reviewsLocal points the view at what a fetch-local bundle reviews.
func (c *fetchRunCtx) reviewsLocal(mode *localMode) {
	if c.extensions == nil {
		return
	}
	// A staged bundle's head is the tree of its index, so a later `git add`
	// changes nothing the programs see.
	c.extensions.rev = mode.headSHA
	if mode.kind == modeWorktree {
		c.extensions.rev = mode.contentTree
	}
}

// extensionEvidence is the bundle record's document.
type extensionEvidence struct {
	SchemaVersion string `json:"schema_version"`
	// ContentTree is the git tree the programs saw.
	ContentTree string                    `json:"content_tree"`
	Extensions  []*extensioncore.Evidence `json:"extensions"`
}

// dropOldEvidence removes what an earlier fetch's extensions reported, before
// this one writes any bundle content: a refusal anywhere after that must leave
// no old report beside a new diff. The context goes with it, as does any
// context when programs are about to run. The context goes first: the record is
// what tells a later fetch there is one to remove.
func dropOldEvidence(ctx2 *fetchRunCtx) *core.RefusalError {
	path := ctx2.dir + "/" + extensionEvidenceFile
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) && ctx2.extensions == nil {
		return nil
	}
	if err := writeContextFiles(ctx2.dir, nil, ""); err != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not remove the old context: %v", err)}
	}
	if err := storepath.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not remove %s: %v", path, err)}
	}
	return nil
}

// runExtensions runs the requested extensions over the reviewed content, adds
// each report to the bundle's untrusted context and writes the structured
// record.
func runExtensions(ctx context.Context, ctx2 *fetchRunCtx) error {
	run := ctx2.extensions
	if run == nil {
		return nil
	}
	tree, err := run.contentTree(ctx)
	if err != nil {
		return err
	}
	content, err := run.view(ctx2, tree)
	if err != nil {
		return err
	}
	record := extensionEvidence{SchemaVersion: "1", ContentTree: tree}
	if record.Extensions, err = run.scan(ctx, ctx2, content); err != nil {
		return err
	}
	return writeRecord(ctx2.dir+"/"+extensionEvidenceFile, &record)
}

func writeRecord(path string, record *extensionEvidence) error {
	raw, err := jq.MarshalIndent(record, "", "  ")
	if err != nil {
		return jq.Sealed("encode the extension record", err)
	}
	return atomic.WriteFile(path, append(raw, '\n'))
}

// scan runs each program and adds its report to the bundle's context.
func (run *extensionRun) scan(ctx context.Context, ctx2 *fetchRunCtx, content extensioncore.Content) ([]*extensioncore.Evidence, error) {
	var reports []*extensioncore.Evidence
	if w := run.host.EnvWarning(); w != "" {
		ctx2.runner.Warn(w)
	}
	for i := range run.listed {
		report, err := run.host.Scan(ctx, &run.listed[i], content)
		if err != nil {
			return nil, err //nolint:wrapcheck // already a typed refusal
		}
		reports = append(reports, report)
		ctx2.contextFiles = dedupeContextFiles(append(ctx2.contextFiles, contextFile{
			source: extensionSource + report.Name, role: contextRoleContext, ext: markdownExt,
			body: []byte(report.Markdown()),
		}))
		reportExtension(ctx2.runner, report)
	}
	return reports, nil
}

// contentTree is the git tree the programs see.
func (run *extensionRun) contentTree(ctx context.Context) (string, error) {
	first := run.listed[0].Name
	if run.rev == "" {
		//nolint:wrapcheck // a typed refusal
		return "", extensioncore.ContentUnavailable(first, "this bundle names no content to export")
	}
	tree, err := run.git.ExportedTree(ctx, run.rev)
	if err != nil {
		return "", extensioncore.ContentUnavailable(first, core.Msgf( //nolint:wrapcheck // a typed refusal
			"commit %s is not in this checkout (%v): fetch it with `git fetch`, then re-run", run.rev, err))
	}
	return tree, nil
}

// view is what every program of the run is shown.
func (run *extensionRun) view(ctx2 *fetchRunCtx, tree string) (extensioncore.Content, error) {
	changed, err := changedLines(ctx2.dir)
	if err != nil {
		return extensioncore.Content{}, err
	}
	keep, err := viewFilter(ctx2)
	if err != nil {
		return extensioncore.Content{}, err
	}
	return extensioncore.Content{
		Changed: changed,
		Fill: func(ctx context.Context, view string) ([]string, error) {
			return run.git.Export(ctx, tree, view, contenttree.ExportLimits{
				Files: viewMaxFiles, FileBytes: viewMaxFileBytes, TotalBytes: viewMaxTotalBytes,
			}, keep)
		},
	}, nil
}

// reportExtension prints one run's outcome, as a warning when it is
// incomplete.
func reportExtension(r *session, report *extensioncore.Evidence) {
	line := core.Msgf("extension %s: %s, %d unverified candidate(s) (a clean scan never means safe)",
		report.Name, report.Status, len(report.Candidates))
	if report.Status == extensioncore.StatusIncomplete {
		r.Warn(line + core.Msgf(": %s", report.Reason))
		return
	}
	fmt.Fprintln(r.Human, line)
}

// viewFilter withholds from the view what the review withholds from the
// model: the secret set, the exclusion rules and the operator's privacy globs.
// A rename is withheld under both names when either one is.
func viewFilter(ctx2 *fetchRunCtx) (func(string) bool, error) {
	policy, err := loadExclusionPolicy(ctx2)
	if err != nil {
		return nil, err
	}
	raw, err := noblock.ReadFile(ctx2.dir + suffixRawDiff)
	if err != nil {
		return nil, &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not read the bundle's diff: %v", err)}
	}
	secrets := exclude.Secrets()
	privacy := ctx2.runner.privacy
	withheld := func(path, old string) bool {
		_, drop := exclusionRule(secrets, policy.defaults, policy.explicit, policy.attrs, path, old)
		return drop || privacy.Excluded(path) || old != "" && privacy.Excluded(old)
	}
	renamed := bothNames(hunks.Files(string(raw)), withheld)
	return func(path string) bool { return !renamed[path] && !withheld(path, "") }, nil
}

// bothNames are the old and new name of every rename that is withheld.
func bothNames(files []hunks.File, withheld func(path, old string) bool) map[string]bool {
	out := map[string]bool{}
	for i := range files {
		if path, old := files[i].Path, files[i].OldPath; old != "" && old != path && withheld(path, old) {
			out[path], out[old] = true, true
		}
	}
	return out
}

// changedLines reads the bundle's new-side hunks, grouped by file.
func changedLines(dir string) ([]extensioncore.Changed, error) {
	raw, err := noblock.ReadFile(dir + suffixHunksTSV)
	if err != nil {
		return nil, &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not read the bundle's hunks: %v", err)}
	}
	var out []extensioncore.Changed
	index := map[string]int{}
	for line := range strings.Lines(string(raw)) {
		path, lines, ok := newSideHunk(strings.TrimSuffix(line, "\n"))
		if !ok {
			continue
		}
		at, ok := index[path]
		if !ok {
			at = len(out)
			index[path] = at
			out = append(out, extensioncore.Changed{Path: path, Ranges: [][2]int{}})
		}
		out[at].Ranges = append(out[at].Ranges, lines)
	}
	return out, nil
}

// newSideHunk reads one hunks.tsv row, false unless it is a new-side range. A
// path may hold a tab, so the three columns are read from the end.
func newSideHunk(row string) (path string, lines [2]int, ok bool) {
	fields := strings.Split(row, "\t")
	if len(fields) <= hunkColumns || fields[len(fields)-hunkColumns] != hunkSideNew {
		return "", lines, false
	}
	start, err1 := strconv.Atoi(fields[len(fields)-2])
	end, err2 := strconv.Atoi(fields[len(fields)-1])
	if err1 != nil || err2 != nil || start < 1 || end < start {
		return "", lines, false
	}
	return strings.Join(fields[:len(fields)-hunkColumns], "\t"), [2]int{start, end}, true
}
