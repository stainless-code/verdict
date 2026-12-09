package fetchcore

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/identity"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/provenance"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// runLocalTail owns the fetch-local block: worktree/staged/range/branch/
// stash diff modes sharing the cap/chunk/budget/prompt planes, returning
// the envelope data and next step for the adapter to render.
func runLocalTail(ctx context.Context, ctx2 *fetchRunCtx, req *LocalRequest) (*core.FetchData, string, error) {
	r := ctx2.runner
	f := &req.Flags
	mode, dir, slug, ref := localSetup(ctx, ctx2, req, f)
	if ref != nil {
		return nil, "", ref
	}
	if !f.Worktree {
		return runLocalBuild(ctx, ctx2, req, f, r, dir, slug, &mode)
	}
	stage, sref := ctx2.previewStage()
	if sref != nil {
		return nil, "", sref
	}
	iso, created, iref := setupIsolation(ctx, r, slug, &mode, stage)
	if iref != nil {
		return nil, "", iref
	}
	if !created {
		return runLocalBuild(ctx, ctx2, req, f, r, dir, slug, &mode)
	}
	r.iso = iso
	defer iso.cleanup(ctx, r)
	fmt.Fprint(r.Human, core.Msgf("worktree: %s (temporary isolated checkout; removed on exit)\n", iso.dir))
	return runLocalBuild(ctx, ctx2, req, f, r, dir, slug, &mode)
}

// runLocalBuild owns the source read and the exclusion filter before the
// shared tail: a scan synthesizes its diff from the filesystem, every other
// mode reads git.
func runLocalBuild(
	ctx context.Context, ctx2 *fetchRunCtx, req *LocalRequest, f *LocalFlags,
	r *session, dir, slug string, mode *localMode,
) (*core.FetchData, string, error) {
	if ref := localPolicy(ctx, ctx2, req, f, r, mode); ref != nil {
		return nil, "", ref
	}
	listed, numstat, staged, ref := localDiffStage(ctx, req, f, r, dir, mode)
	if ref != nil {
		return nil, "", ref
	}
	if ref := localResolve(ctx, ctx2, req, f, mode, listed, staged); ref != nil {
		return nil, "", ref
	}
	return localBundleTail(ctx, ctx2, req, f, r, dir, slug, mode, listed, numstat)
}

// localDiffStage resolves the bundle's diff source and returns the file list
// and numstat every downstream gate reads, plus the staged diff text for a
// source that synthesizes it in memory (a scan). A diff mode writes full.diff
// itself; a scan's bytes stay staged until the exclusion filter publishes
// them, so a refusal between the two can never leave unfiltered content in the
// bundle.
func localDiffStage(
	ctx context.Context, req *LocalRequest, f *LocalFlags,
	r *session, dir string, mode *localMode,
) (string, string, *string, error) {
	if len(f.Scan) > 0 {
		raw, listed, numstat, ref := localScan(ctx, r, req, f)
		if ref != nil {
			return "", "", nil, ref
		}
		return listed, numstat, &raw, nil
	}
	if ref := localDiff(ctx, r, dir, mode, f.Paths); ref != nil {
		return "", "", nil, ref
	}
	listed, numstat := localFileStats(ctx, r, mode, f.Paths)
	return listed, numstat, nil, nil
}

// localBundleTail owns everything after the exclusion filter: the spend gate,
// the cap gate, the measurements, the stores, and the tail. A preview already
// has its payload, so the tail stops here — no bundle, no model.
func localBundleTail(
	ctx context.Context, ctx2 *fetchRunCtx, req *LocalRequest, f *LocalFlags,
	r *session, dir, slug string, mode *localMode, listed, numstat string,
) (*core.FetchData, string, error) {
	if ctx2.previewData != nil {
		return nil, "", nil
	}
	budget, budgetErr := localBudgetGates(ctx2, f, req.RepoRootPath(), dir)
	if budgetErr != nil {
		return nil, "", budgetErr
	}
	fc, chunkActive, capErr := localCap(ctx2, dir, f.ChunkFlag)
	if capErr != nil {
		return nil, "", capErr
	}
	total, adds, dels, diffSHA, serr := localStats(ctx, r, dir, listed, numstat, len(f.Scan) > 0, f.Paths)
	if serr != nil {
		return nil, "", serr
	}
	if ref := localStores(ctx2, r, dir, slug, listed, numstat); ref != nil {
		return nil, "", ref
	}
	return localFinish(ctx, ctx2, req, f, r, dir, &budget, fc, chunkActive, mode, listed, total, adds, dels, diffSHA)
}

// localPolicy applies the fetch-local policy stack up to the trusted-base
// parse: head controls, phase one, and the warnings and privacy view. The
// full plan waits for the actual diff files, so no group-blind spend gate
// runs here.
func localPolicy(
	ctx context.Context, ctx2 *fetchRunCtx, req *LocalRequest,
	f *LocalFlags, r *session, mode *localMode,
) error {
	controlsRoot := localGitRoot(req, f)
	if r.iso != nil {
		controlsRoot = r.iso.dir
	}
	if ref := resolveControls(ctx, ctx2, "", controlsRoot, mode.baseSHA, f.HeadControls, mode.kind == modeScan); ref != nil {
		return ref
	}
	rc, ref := resolvePhaseOne(ctx2.env, req.SettingsPath, f.ChunkFlag)
	if ref != nil {
		return ref
	}
	ctx2.runCfg = rc
	rc.root = localGitRoot(req, f)
	for _, warn := range rc.envWarns {
		r.Warn(warn)
	}
	r.privacy = rc.resolved.Privacy
	return nil
}

// localResolve completes the plan over the actual listed files before caps,
// chunking, or any model-facing export.
func localResolve(
	ctx context.Context, ctx2 *fetchRunCtx, req *LocalRequest,
	f *LocalFlags, mode *localMode, listed string, staged *string,
) error {
	rc := ctx2.runCfg
	if err := rc.resolveLocalPhaseTwo(
		ctx, ctx2.runner.commander, mode.baseSHA, f.ChunkFlag, listedInputs(ctx2.dir, listed), req.SettingsPath,
	); err != nil {
		return err
	}
	if ref := resolveLensPacks(ctx2); ref != nil {
		return ref
	}
	ctx2.runner.privacy = rc.resolved.Privacy
	ctx2.stagedDiff = staged
	return filterExcluded(ctx2)
}

// localGitRoot is the checkout a local run's base-commit reads run in: the
// reviewed repository root, or the caller-named checkout when the bundle is
// written elsewhere (verdict demo keeps every artifact in a disposable temp
// dir while the base controls still come from the operator's tree). Bundle
// paths never use it.
func localGitRoot(req *LocalRequest, f *LocalFlags) string {
	if f.RepoLayerRoot != "" {
		return f.RepoLayerRoot
	}
	return req.RepoRootPath()
}

// localSlugGate owns the fetch-local name gate: empty, numeric, and
// local-prefixed names refuse typed.
func localSlugGate(pr, slug string) *core.RefusalError {
	if slug == "" || slug == "local" {
		return &core.RefusalError{Code: codeBadSlug, Message: core.Msgf("name '%s' sanitizes to nothing — pass a usable bundle name", pr)}
	}
	if readcommon.IsDigits(slug) {
		return &core.RefusalError{Code: codeBadSlug, Message: core.Msgf("'%s' looks like a PR number — use fetch for PRs", slug)}
	}
	if strings.HasPrefix(slug, "local-") {
		return &core.RefusalError{Code: codeBadSlug, Message: "no local- prefix needed — the store adds it"}
	}
	return nil
}

// localModeCount counts the selected diff sources for the exclusivity gate.
// A scan is a source of its own: it selects files, not a git change.
func localModeCount(f *LocalFlags) int {
	modes := 0
	if len(f.Scan) > 0 {
		modes++
	}
	if f.RangeSpec != "" {
		modes++
	}
	if f.BaseRef != "" {
		modes++
	}
	if f.Staged {
		modes++
	}
	if f.HasStash {
		modes++
	}
	return modes
}

// localBundleDir resolves the fetch-local bundle directory and refuses a
// symlinked leaf before controls.json or the diff is written into it.
func localBundleDir(root, slug string) (string, *core.RefusalError) {
	dir, ref := readcommon.ResolveBundleDir(root, "local-"+slug)
	if ref != nil {
		return "", ref
	}
	return dir, refuseSymlinkedBundleDir(root, dir)
}

// openLocalBundle makes the run's first writes safe: a consented run's ledger
// is checked, then any delta an earlier remote fetch left is dropped, because a
// fetch-local run never owns --base-sha and is always non-delta.
func openLocalBundle(consent bool, dir string) *core.RefusalError {
	if ref := checkConsentedLedger(consent, dir); ref != nil {
		return ref
	}
	return clearStaleIncremental(dir)
}

// localSetup owns the fetch-local preamble: slug gate, worktree check,
// mode resolution, and the bundle directory.
func localSetup(
	ctx context.Context, ctx2 *fetchRunCtx, req *LocalRequest, f *LocalFlags,
) (localMode, string, string, error) {
	slug := localSlug(req.Pr)
	if ref := localSlugGate(req.Pr, slug); ref != nil {
		return localMode{}, "", "", ref
	}
	dir, ref := localPreviewDir(ctx2, req, slug)
	if ref != nil {
		return localMode{}, "", "", ref
	}
	ctx2.dir = dir
	if ref := openLocalBundle(f.BudgetConsent, dir); ref != nil {
		return localMode{}, "", "", ref
	}
	if res, err := ctx2.runner.run(ctx, gitCmdRevParse, "--is-inside-work-tree"); err != nil {
		_ = res
		return localMode{}, "", "", &core.RefusalError{Code: "not-a-repo", Message: "fetch-local runs inside a git worktree"}
	}
	branch := ctx2.runner.gitLineOrEmpty(ctx, modeBranch, "--show-current")
	if ref := localSelectorGate(f); ref != nil {
		return localMode{}, "", "", ref
	}
	mode, err := localModeStage(ctx, ctx2, f, branch)
	if err != nil {
		return localMode{}, "", "", err
	}
	if ref := localStateDir(ctx2, req); ref != nil {
		return localMode{}, "", "", ref
	}
	return mode, dir, slug, nil
}

// localModeStage resolves the one diff source a run reads and refuses a second
// selector, then proves the spend ledger is readable before any bytes are read.
func localModeStage(ctx context.Context, ctx2 *fetchRunCtx, f *LocalFlags, branch string) (localMode, error) {
	if localModeCount(f) > 1 {
		return localMode{}, &core.RefusalError{
			Code:    core.CodeBadFlags,
			Message: "--range/--base/--staged/--stash/--scan are mutually exclusive",
		}
	}
	mode, err := resolveLocalMode(ctx, ctx2.runner, f, branch)
	if err != nil {
		return localMode{}, err
	}
	if _, err := measuredUsage(ctx2.runner); err != nil {
		return localMode{}, err
	}
	return mode, nil
}

// localSelectorGate refuses the selector combinations the count cannot see: a
// scan reads the live tree (no isolated checkout) and already selects its own
// files (no pathspec filter).
func localSelectorGate(f *LocalFlags) *core.RefusalError {
	if len(f.Scan) == 0 {
		return nil
	}
	if f.Worktree {
		return &core.RefusalError{
			Code:    core.CodeBadFlags,
			Message: "--scan and --worktree are mutually exclusive — a scan reads the live tree",
		}
	}
	if len(f.Paths) > 0 {
		return &core.RefusalError{
			Code:    core.CodeBadFlags,
			Message: "--scan and -- <paths> are mutually exclusive — --scan already selects the files",
		}
	}
	return nil
}

// localStateDir prepares the state directory a real fetch-local run writes
// into. A preview writes none.
func localStateDir(ctx2 *fetchRunCtx, req *LocalRequest) *core.RefusalError {
	if ctx2.preview {
		return nil
	}
	if ref := ensureBundleState(req.RepoRootPath()); ref != nil {
		return ref
	}
	if ref := ctx2.claimBundleDir(req.RepoRootPath(), ctx2.dir); ref != nil {
		return ref
	}
	return dropOldEvidence(ctx2)
}

// localPreviewDir resolves where a fetch-local run stages its reads: the
// throwaway preview directory when previewing, else the bundle directory the
// state store owns.
func localPreviewDir(ctx2 *fetchRunCtx, req *LocalRequest, slug string) (string, *core.RefusalError) {
	if !ctx2.preview {
		return localBundleDir(req.RepoRootPath(), slug)
	}
	return ctx2.previewStage()
}

// localBudgetGates runs the single spend gate over the full plan, then
// prepares the bundle directory. The same state rides the tail receipt, so
// the gate result is never a discarded local shadow.
func localBudgetGates(ctx2 *fetchRunCtx, f *LocalFlags, root, dir string) (budgetState, error) {
	r := ctx2.runner
	resolved := ctx2.runCfg.resolved
	budget := resolveBudget(r, resolved)
	if err := budgetGate(r, &budget, resolved, f.BudgetConsent); err != nil {
		return budget, err
	}
	if ref := ensureBundleState(root); ref != nil {
		return budget, ref
	}
	if ref := ensureBundleDir(root, dir); ref != nil {
		return budget, ref
	}
	return budget, nil
}

// localDiff owns the fetch-local diff read: the mode diff runs with its
// stderr sidecar, and full.diff lands (empty on failure, like `>`). A
// working-tree bundle is named first and read tree to tree from that name,
// so its diff is exactly the content it records. Otherwise, under an
// isolated checkout the explicit commit pair replaces the mode's live-tree
// refs, so the bytes come from the checkout, not the worktree.
func localDiff(ctx context.Context, r *session, dir string, mode *localMode, paths []string) error {
	nameWorktree(ctx, r, mode)
	diffRes, err := readLocalDiff(ctx, r, mode, paths)
	if werr := writeErrFile(dir+suffixDiffErr, diffRes.Stderr); werr != nil {
		return werr
	}
	if err != nil {
		return localDiffFail(dir, diffRes.Stderr)
	}
	if err := captureWorktreeIdentity(ctx, r, mode, paths, diffRes); err != nil {
		return err
	}
	captureContentTree(ctx, r, mode)

	if werr := atomic.WriteFile(dir+suffixFullDiff, []byte(diffRes.Stdout)); werr != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(msgWriteFullDiff, dir, werr)}
	}
	return nil
}

// readLocalDiff reads the bundle's diff: tree to tree for a named
// working-tree bundle, else the mode's (or the isolated checkout's) refs.
func readLocalDiff(ctx context.Context, r *session, mode *localMode, paths []string) (core.Result, error) {
	if refs := mode.contentRefs(); refs != nil {
		return r.run(ctx, slices.Concat([]string{gitCmdDiff}, refs, paths)...)
	}
	diffArgs := append(mode.diffArgs(), paths...)
	if r.iso != nil {
		diffArgs = append([]string{gitCmdDiff, r.iso.base, r.iso.head}, paths...)
	}
	return r.git(ctx, diffArgs...)
}

// captureWorktreeIdentity records worktree_diff_sha256, the live worktree
// diff record's freshness check compares later (against HEAD, or the empty
// tree before the first commit). It is the working tree's
// identity, not the content binding, so a bundle whose diff was read some
// other way (a path filter, a checkout, a named tree) reads it on its own.
func captureWorktreeIdentity(ctx context.Context, r *session, mode *localMode, paths []string, live core.Result) error {
	if !mode.dirty {
		return nil
	}
	if len(paths) > 0 || r.iso != nil || mode.contentRefs() != nil {
		result, err := r.run(ctx, gitCmdDiff, mode.worktreeBase())
		if err != nil {
			return jq.Sealed("read tracked working tree", err)
		}
		live = result
	}
	sum := sha256.Sum256([]byte(live.Stdout))
	mode.worktreeDiffSHA = hex.EncodeToString(sum[:])
	return nil
}

// localDiffFail owns the failed-diff fork: the empty truncation lands
// first, then the typed refusal carries gh's excerpt.
func localDiffFail(dir, stderr string) error {
	if ref := truncateEmpty(dir + suffixFullDiff); ref != nil {
		return ref
	}
	return &core.RefusalError{Code: "diff-failed", Message: core.Msgf("git diff failed: %s", headBytes(stderr, numExcerpt))}
}

// localCap owns the fetch-local cap gate: resolution and the over-cap
// fork (chunks armed or typed refusal with split candidates).
func localCap(ctx2 *fetchRunCtx, dir string, chunkFlag bool) (fetchCap, bool, error) {
	r := ctx2.runner
	resolved := ctx2.runCfg.resolved
	fc := resolveFetchCap(r, resolved)
	chunkActive, ref := checkDiffSize(r, resolved, dir+suffixFullDiff, fc, chunkFlag)
	if ref != nil {
		return fc, false, ref
	}
	return fc, chunkActive, nil
}

// localStats derives the bundle measurements and the advisory warnings. A scan
// already reviewed the working tree, so the untracked-files warning (which says
// those files were left out of a diff) would be false for it.
func localStats(
	ctx context.Context, r *session, dir, listed, numstat string, scan bool, paths []string,
) (total, adds, dels int, diffSHA string, err error) {
	if herr := buildHunksTSV(dir+suffixFullDiff, dir+suffixHunksTSV); herr != nil {
		return 0, 0, 0, "", herr
	}
	fi, statErr := os.Stat(dir + suffixFullDiff)
	if statErr == nil && fi.Size() > 0 && !hasHunkHeader(readOptional(dir+suffixFullDiff)) {
		r.Warn("no @@ hunks — binary/mode-only changes; bundle kept, anchors unchecked, everything kept")
	}
	diffSHA = sha256Hex(dir + suffixFullDiff)
	total, adds, dels = localCounts(listed, numstat)
	if !scan {
		writeLocalUntrackedWarns(ctx, r, paths)
	}
	writeLocalBinaryWarns(r, numstat)
	if len(paths) > 0 && !hasNonEmptyLine(listed) {
		shown := strings.Join(paths, spaceSep) + " "
		r.Warn(fmt.Sprintf("paths filter matched nothing: %s— bundle empty, review proceeds on empty diff", shown))
	}
	return total, adds, dels, diffSHA, nil
}

func localStores(ctx2 *fetchRunCtx, r *session, dir, slug, listed, numstat string) error {
	if err := writeLocalTOC(ctx2, slug, listed, numstat); err != nil {
		return err
	}
	fmt.Fprint(r.Human, core.Msgf("» roles -> %s/roles.txt (heuristic file roles for triage)\n", r.display(dir)))
	if err := atomic.WriteFile(dir+"/roles.txt", []byte(rolesForPathsText(withoutExcluded(ctx2, listed)))); err != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not write %s/roles.txt: %v", dir, err)}
	}
	if ref := emitContext(ctx2); ref != nil {
		return ref
	}
	if err := ensureStore(dir); err != nil {
		return err
	}
	if ref := writeSensitiveManifest(r, dir, listed); ref != nil {
		return ref
	}
	writeKBRecall(ctx2, dir, listed)
	writeRevertsNote(ctx2, dir, listed)
	writeLensBodies(ctx2, listed)
	return nil
}

// localFinish owns the fetch-local tail: source.json, the done/next
// lines, the opt-in chunks, and the typed data for the adapter's envelope.
func localFinish(
	ctx context.Context, ctx2 *fetchRunCtx, req *LocalRequest, f *LocalFlags, r *session,
	dir string, budget *budgetState, fc fetchCap, chunkActive bool, mode *localMode,
	listed string, total, adds, dels int, diffSHA string,
) (*core.FetchData, string, error) {
	slug := localSlug(req.Pr)
	toolVersion := provenance.ToolVersion(ctx2.root)
	now := core.NowUTC(r.Now())
	model, _ := ctx2.env["REVIEW_MODEL"]
	ident, err := writeIdentityFile(ctx, r.commander, dir, mode.headSHA, mode.baseSHA)
	if err != nil {
		return nil, "", err
	}
	if err := writeSourceJSON(dir, req.Repo, mode, slug, diffSHA, total, adds, dels, toolVersion, model, now, ident); err != nil {
		return nil, "", err
	}
	chunkJSON, ref := maybeWriteChunks(r.Diag, dir, fc.maxBytes, chunkActive,
		groupLimits(ctx2.runCfg.resolved, f.ChunkFlag), mode.headSHA, mode.baseSHA, fc.source, r.privacy.Exclusions)
	if ref != nil {
		return nil, "", ref
	}
	data, next, err := fetchTailLocal(ctx, ctx2, req, f, budget, &fc, chunkJSON, mode, listed, total, adds, dels)
	if err != nil {
		return nil, "", err
	}
	shown := r.display(dir)
	fmt.Fprint(r.Human, core.Msgf(
		"done: %s/source.json %s/full.diff %s/toc.txt %s/roles.txt (%d files)\n", shown, shown, shown, shown, total))
	// The human next line names context.txt exactly as the envelope's next
	// does: --context and --spec reach the agent through that file.
	fmt.Fprint(r.Human, core.Msgf("next: feed %s/procedure.md + "+
		"%s/source.json + %s%s%s to any agent; ask it to write %s/review.json\n",
		dir, dir, diffFeed(dir, chunkActive, fullDiffFile), impactFeed(dir, f.Index), contextFeed(dir), dir))
	return data, next, nil
}

// localSlug owns the fetch-local slug pipeline on bytes: ASCII-lowercase,
// non-[a-z0-9-] runs to one dash, trim dashes, first 48 bytes.
func localSlug(pr string) string {
	lower := readcommon.ASCIILower(pr)
	var sb strings.Builder
	sb.Grow(len(lower))
	dash := false
	for i := range len(lower) {
		c := lower[i]
		if slugKeep(c) {
			sb.WriteByte(c)
			dash = false
			continue
		}
		if !dash {
			sb.WriteByte('-')
			dash = true
		}
	}
	slug := strings.Trim(sb.String(), "-")
	if len(slug) > numSlugMax {
		slug = slug[:numSlugMax]
	}
	return slug
}

// slugKeep owns the slug character class: ASCII alnum and dash survive.
func slugKeep(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-'
}

// localMode is one resolved fetch-local diff source.
type localMode struct {
	kind            string
	baseSHA         string
	headSHA         string
	headRef         string
	rangeVal        string
	worktreeDiffSHA string
	// contentTree is the reviewed content's git tree id (source.json
	// content_tree), what a local bundle's VERIFIED claims are graded on.
	contentTree string
	// emptyTree is the base of a repository with no commit, whose id depends
	// on its object format; empty when there is a base commit.
	emptyTree string
	dirty     bool
}

// diffArgs owns the per-kind diff argv (paths appended by the caller).
func (m *localMode) diffArgs() []string {
	switch m.kind {
	case modeStash:
		return []string{gitCmdDiff, m.baseSHA, m.headSHA}
	case modeRange:
		return []string{gitCmdDiff, m.baseSHA, m.headSHA}
	case modeBranch:
		// The stored head SHA, never a HEAD resolved again at read time: the
		// diff and content_tree name the same commit even if HEAD moves.
		return []string{gitCmdDiff, m.baseSHA, m.headSHA}
	case modeStaged:
		return append([]string{gitCmdDiff}, m.stagedRefs()...)
	default:
		return []string{gitCmdDiff, m.worktreeBase()}
	}
}

// worktreeBase is what a working-tree diff reads from: HEAD, or on a
// repository with no commit the empty tree of its object format, as the staged
// read does. The id is set only where [localMode.resolveBase] ran.
func (m *localMode) worktreeBase() string { return cmp.Or(m.emptyTree, gitHeadRef) }

// stagedRefs is the range every read of a staged bundle uses: HEAD to the tree
// written from the index when the mode resolved, so a later `git add` changes
// none of them.
func (m *localMode) stagedRefs() []string {
	return []string{isolationBase(m), m.headSHA}
}

// resolveLocalMode owns the fetch-local mode resolution.
func resolveLocalMode(ctx context.Context, s *session, f *LocalFlags, branch string) (localMode, error) {
	switch {
	case len(f.Scan) > 0:
		return resolveScanMode(ctx, s)
	case f.HasStash:
		return resolveStashMode(ctx, s, f)
	case f.RangeSpec != "":
		return resolveRangeMode(ctx, s, f.RangeSpec)
	case f.BaseRef != "":
		return resolveBaseMode(ctx, s, f, branch)
	case f.Staged:
		return resolveStagedMode(ctx, s)
	default:
		return resolveWorktreeMode(ctx, s, branch)
	}
}

// resolveScanMode is the scan source's mode. No commit describes the diff, so
// the head stays empty like a dirty worktree's, while HEAD remains the trusted
// base the review controls and the run bundle are read from. Only an unborn
// HEAD git positively confirms reads no base: any other failure to resolve it —
// a detached HEAD with its commit gone, a corrupt object store, a transient git
// failure — refuses rather than reviewing with the controls silently skipped.
func resolveScanMode(ctx context.Context, s *session) (localMode, error) {
	base, err := s.gitLine(ctx, gitCmdRevParse, flagVerify, gitHeadRef)
	if err == nil {
		return localMode{kind: modeScan, baseSHA: base, headRef: modeScan, dirty: true}, nil
	}
	if s.missing(err) {
		return localMode{}, err
	}
	if ref := scanUnbornRefusal(ctx, s); ref != nil {
		return localMode{}, ref
	}
	return localMode{kind: modeScan, headRef: modeScan, dirty: true}, nil
}

// scanUnbornRefusal returns nil only when git confirms HEAD is a symbolic ref
// to a branch that holds no commit yet. A detached HEAD, an unreadable branch,
// a branch that resolves after all (so the first read was transient), or a
// status read that never reports the unborn marker refuses: a scan may skip the
// base only when git says there is none, never because a read happened to fail.
func scanUnbornRefusal(ctx context.Context, s *session) *core.RefusalError {
	branch, err := s.gitLine(ctx, "symbolic-ref", "-q", gitHeadRef)
	if err != nil || branch == "" {
		return &core.RefusalError{
			Code:    CodeFetchFailed,
			Message: "could not resolve HEAD: --scan needs a commit to review against, or an unborn branch",
		}
	}
	res, rerr := s.run(ctx, gitCmdRevParse, flagVerify, "-q", branch)
	if rerr == nil && strings.TrimSpace(res.Stdout) != "" {
		return &core.RefusalError{
			Code:    CodeFetchFailed,
			Message: "HEAD resolved on a second read — re-run the scan",
		}
	}
	if !scanUnbornBranch(ctx, s) {
		return &core.RefusalError{
			Code:    CodeFetchFailed,
			Message: "could not confirm HEAD is unborn: --scan needs a commit to review against, or an unborn branch",
		}
	}
	return nil
}

// scanUnbornBranch asks git status for the porcelain-v2 branch oid marker that
// only an unborn HEAD produces. A status that fails, or that names a commit,
// is not positive proof, so the caller refuses instead of skipping the base.
func scanUnbornBranch(ctx context.Context, s *session) bool {
	res, err := s.run(ctx, gitCmdStatus, "--porcelain=v2", "--branch")
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(res.Stdout, newline) {
		if strings.TrimSpace(line) == scanUnbornOID {
			return true
		}
	}
	return false
}

func resolveStashMode(ctx context.Context, s *session, f *LocalFlags) (localMode, error) {
	if _, err := s.run(ctx, gitCmdRevParse, "-q", flagVerify, stashRefPrefix+f.StashN+"}"); err != nil {
		return localMode{}, &core.RefusalError{
			Code:    "bad-stash",
			Message: core.Msgf("no such stash: stash@{%s} (see git stash list)", f.StashN),
		}
	}
	head := s.gitLineOrEmpty(ctx, gitCmdRevParse, stashRefPrefix+f.StashN+"}^{commit}")
	base := s.gitLineOrEmpty(ctx, gitCmdRevParse, stashRefPrefix+f.StashN+"}^")
	ref := "stash@{" + f.StashN + "}"
	return localMode{kind: modeStash, baseSHA: base, headSHA: head, headRef: ref, rangeVal: ref}, nil
}

// resolveBaseMode owns the base mode: the merge-base with HEAD bounds a
// branch-style diff.
func resolveBaseMode(ctx context.Context, s *session, f *LocalFlags, branch string) (localMode, error) {
	mb, err := s.gitLine(ctx, "merge-base", f.BaseRef, gitHeadRef)
	if err != nil {
		return localMode{}, &core.RefusalError{Code: "bad-base", Message: core.Msgf("no merge-base with '%s'", f.BaseRef)}
	}
	head := s.gitLineOrEmpty(ctx, gitCmdRevParse, gitHeadRef)
	headRef := branch
	if headRef == "" {
		headRef = gitHeadRef
	}
	return localMode{kind: modeBranch, baseSHA: mb, headSHA: head, headRef: headRef, rangeVal: f.BaseRef + "...HEAD"}, nil
}

func resolveStagedMode(ctx context.Context, s *session) (localMode, error) {
	mode := localMode{kind: modeStaged, headRef: keyIndex, rangeVal: "HEAD:index"}
	var err error
	if mode.headSHA, err = s.gitLine(ctx, "write-tree"); err != nil {
		return localMode{}, unwritableIndex(ctx, s, err)
	}
	return mode, mode.resolveBase(ctx, s)
}

// unwritableIndex refuses a staged review whose index has no tree: reading it
// live instead would let it change between one read and the next.
func unwritableIndex(ctx context.Context, s *session, err error) error {
	if s.missing(err) {
		return err
	}
	if s.gitLineOrEmpty(ctx, "ls-files", "--unmerged") != "" {
		return &core.RefusalError{
			Code: codeConflictedTree,
			Message: "the index has unmerged paths, so it has no tree to review — " +
				"resolve them (or abort the merge), then re-run",
		}
	}
	return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("git cannot write a tree from the index: %v", err)}
}

func resolveWorktreeMode(ctx context.Context, s *session, branch string) (localMode, error) {
	headRef := branch
	if headRef == "" {
		headRef = "worktree"
	}
	mode := localMode{kind: modeWorktree, headRef: headRef, rangeVal: "HEAD:worktree", dirty: true}
	return mode, mode.resolveBase(ctx, s)
}

// resolveBase sets the base commit, or on a repository with none its empty
// tree.
func (m *localMode) resolveBase(ctx context.Context, s *session) error {
	if m.baseSHA = s.gitLineOrEmpty(ctx, gitCmdRevParse, gitHeadRef); m.baseSHA != "" {
		return nil
	}
	// No input: the id of a tree with nothing in it.
	tree, err := s.gitLine(ctx, "hash-object", "-t", "tree", "--stdin")
	switch {
	case s.missing(err):
		return err
	case err != nil:
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("git cannot name the empty tree: %v", err)}
	}
	m.emptyTree = tree
	return nil
}

// resolveRangeMode owns the range split: three-dot wins when present,
// merging at the merge-base; otherwise a straight two-sided diff.
func resolveRangeMode(ctx context.Context, s *session, spec string) (localMode, error) {
	if strings.Contains(spec, gitRange3) {
		return resolveThreeDot(ctx, s, spec)
	}
	return resolveTwoDot(ctx, s, spec)
}

// resolveThreeDot owns the three-dot range: the merge-base bounds the
// diff, with both ends resolving.
func resolveThreeDot(ctx context.Context, s *session, spec string) (localMode, error) {
	ra, _, _ := strings.Cut(spec, gitRange3)
	_, rb, _ := strings.CutLast(spec, gitRange3)
	base, err := s.gitLine(ctx, gitCmdRevParse, flagVerify, ra)
	if err != nil {
		return localMode{}, &core.RefusalError{Code: codeBadRange, Message: core.Msgf("cannot resolve range base '%s'", ra)}
	}
	// merge-base takes the resolved base: the rev-parse above both
	// validates the ref (its refusal fires first) and pins the SHA.
	mb, err := s.gitLine(ctx, "merge-base", base, rb)
	if err != nil {
		return localMode{}, &core.RefusalError{Code: codeBadRange, Message: core.Msgf("no merge-base for '%s'", spec)}
	}
	head, err := s.gitLine(ctx, gitCmdRevParse, flagVerify, rb+"^{commit}")
	if err != nil {
		return localMode{}, &core.RefusalError{Code: codeBadRange, Message: core.Msgf("cannot resolve range head '%s'", rb)}
	}
	return localMode{kind: modeRange, baseSHA: mb, headSHA: head, headRef: rb, rangeVal: spec}, nil
}

// resolveTwoDot owns the two-dot range: a straight two-sided diff, with
// both ends resolving.
func resolveTwoDot(ctx context.Context, s *session, spec string) (localMode, error) {
	ra, rb := spec, spec
	if strings.Contains(spec, "..") {
		ra, _, _ = strings.Cut(spec, "..")
		_, rb, _ = strings.CutLast(spec, "..")
	}
	base, err := s.gitLine(ctx, gitCmdRevParse, flagVerify, ra+"^{commit}")
	if err != nil {
		return localMode{}, &core.RefusalError{Code: codeBadRange, Message: core.Msgf("cannot resolve range base '%s'", ra)}
	}
	head, err := s.gitLine(ctx, gitCmdRevParse, flagVerify, rb+"^{commit}")
	if err != nil {
		return localMode{}, &core.RefusalError{Code: codeBadRange, Message: core.Msgf("cannot resolve range head '%s'", rb)}
	}
	return localMode{kind: modeRange, baseSHA: base, headSHA: head, headRef: rb, rangeVal: spec}, nil
}

// gitLine runs git, returning stdout stripped of trailing newlines. Stderr
// is discarded.
func (s *session) gitLine(ctx context.Context, args ...string) (string, error) {
	res, err := s.run(ctx, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(res.Stdout, newline), nil
}

// gitLineOrEmpty runs git, reading "" on failure with stdout captured.
func (s *session) gitLineOrEmpty(ctx context.Context, args ...string) string {
	line, err := s.gitLine(ctx, args...)
	if err != nil {
		return ""
	}
	return line
}

// truncateEmpty empties the file before a guarded failure: the empty residue
// lands first so a bundle reads the same through every gate. A write error
// itself refuses (unreachable on a writable bundle).
func truncateEmpty(path string) *core.RefusalError {
	if err := atomic.WriteFile(path, []byte{}); err != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not write %s: %v", path, err)}
	}
	return nil
}

// The diff flags and separator the file-list reads share.
const (
	flagNameOnly  = "--name-only"
	flagNoRenames = "--no-renames"
	pathspecSep   = "--"
)

// localFileStats owns the file-list and numstat reads for the mode. A named
// working-tree bundle reads them tree to tree, from the same refs as its
// diff. Otherwise, under an isolated checkout the explicit commit pair
// replaces every mode's live-tree refs (a three-dot A...B list is its
// merge-base-to-head pair, so the file sets match the classic refs exactly).
func localFileStats(ctx context.Context, s *session, mode *localMode, paths []string) (string, string) {
	read, refs := s.git, statRefs(s, mode)
	if named := mode.contentRefs(); named != nil {
		read, refs = s.run, named
	}
	if len(paths) > 0 {
		refs = slices.Concat(refs, []string{pathspecSep}, paths)
	}
	diff := func(opts ...string) (string, bool) {
		res, err := read(ctx, slices.Concat([]string{gitCmdDiff}, opts, refs)...)
		return strings.TrimRight(res.Stdout, newline), err == nil
	}
	fileList, ok := diff(flagNoRenames, flagNameOnly)
	if !ok {
		if fileList, ok = diff(flagNameOnly); !ok {
			fileList = ""
		}
	}
	numstat, ok := diff("--numstat")
	if !ok {
		numstat = ""
	}
	return fileList, numstat
}

// statRefs is the diff range a mode's file-list reads use: the isolated
// checkout's commit pair, or the mode's own refs.
func statRefs(s *session, mode *localMode) []string {
	if s.iso != nil {
		return []string{s.iso.base, s.iso.head}
	}
	switch mode.kind {
	case modeStaged:
		return mode.stagedRefs()
	case modeRange:
		return []string{mode.rangeVal}
	case modeBranch, modeStash:
		// For a branch, baseSHA is already the merge-base the three-dot
		// form would resolve, and headSHA the commit content_tree names.
		return []string{mode.baseSHA, mode.headSHA}
	}
	return []string{mode.worktreeBase()}
}

// rangeBaseRef recovers the --base ref from the stored range spec.
func (m *localMode) rangeBaseRef() string {
	if idx := strings.Index(m.rangeVal, gitRange3); idx >= 0 {
		return m.rangeVal[:idx]
	}
	return m.rangeVal
}

// localCounts owns the total/adds/dels derivation.
func localCounts(listed, numstat string) (total, adds, dels int) {
	total = countNonEmptyLines(listed)
	for _, line := range splitLines(numstat) {
		fields := strings.Fields(line)
		if len(fields) != numStatFields {
			continue
		}
		adds += intOrZero(fields[0])
		dels += intOrZero(fields[1])
	}
	return total, adds, dels
}

// countNonEmptyLines counts the non-empty lines.
func countNonEmptyLines(s string) int {
	n := 0
	for _, line := range splitLines(s) {
		if line != "" {
			n++
		}
	}
	return n
}

func intOrZero(s string) int {
	if !readcommon.IsDigits(s) {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

// hasNonEmptyLine reports whether any line is non-empty.
func hasNonEmptyLine(s string) bool {
	for _, line := range splitLines(s) {
		if line != "" {
			return true
		}
	}
	return false
}

// writeLocalUntrackedWarns owns the untracked-files advisory warning.
func writeLocalUntrackedWarns(ctx context.Context, r *session, paths []string) {
	args := []string{"ls-files", "--others", "--exclude-standard"}
	if len(paths) > 0 {
		args = append(args, pathspecSep)
		args = append(args, paths...)
	}
	res, err := r.run(ctx, args...)
	if err != nil {
		return
	}
	kept := untrackedKept(res.Stdout)
	if len(kept) == 0 {
		return
	}
	shown := untrackedShown(kept)
	if len(kept) > numShownHits {
		r.Warn(fmt.Sprintf("untracked files excluded from bundle (%d): %sand %d more "+
			"(stage or commit to include)", len(kept), shown, len(kept)-numShownHits))
	} else {
		r.Warn(fmt.Sprintf("untracked files excluded from bundle (%d): %s(stage or commit to include)", len(kept), shown))
	}
}

func untrackedKept(stdout string) []string {
	var kept []string
	for _, line := range splitLines(strings.TrimRight(stdout, newline)) {
		if line == "" || strings.HasPrefix(line, ".verdict/") {
			continue
		}
		kept = append(kept, line)
	}
	return kept
}

func untrackedShown(kept []string) string {
	shown := ""
	for _, k := range kept {
		if len(strings.Fields(shown)) >= numShownHits {
			break
		}
		shown += k + spaceSep
	}
	return shown
}

// writeLocalBinaryWarns owns the binary-files advisory warning.
func writeLocalBinaryWarns(r *session, numstat string) {
	kept := binaryKept(numstat)
	if len(kept) == 0 {
		return
	}
	shown := strings.Join(kept[:min(len(kept), numShownHits)], spaceSep) + " "
	if len(kept) > numShownHits {
		r.Warn(fmt.Sprintf("binary files skipped, no hunks (%d): %sand %d more", len(kept), shown, len(kept)-numShownHits))
	} else {
		r.Warn(fmt.Sprintf("binary files skipped, no hunks (%d): %s", len(kept), shown))
	}
}

func binarySkipped(numstat string) []string {
	var skipped []string
	for _, line := range splitLines(numstat) {
		fields := strings.Split(line, "\t")
		if len(fields) == numStatFields && fields[0] == "-" && fields[1] == "-" {
			skipped = append(skipped, fields[2])
		}
	}
	return skipped
}

// binaryKept drops empty entries from the skipped list.
func binaryKept(numstat string) []string {
	var kept []string
	for _, s := range binarySkipped(numstat) {
		if s != "" {
			kept = append(kept, s)
		}
	}
	return kept
}

func writeLocalTOC(ctx2 *fetchRunCtx, slug, listed, numstat string) error {
	withHunks, derr := diffFiles(ctx2.dir+suffixFullDiff, ctx2.dir)
	if derr != nil {
		return derr
	}
	omitted := omittedLocal(listed, withHunks)
	var sb strings.Builder
	fmt.Fprintf(&sb, "# TOC for local %s (%s) — read ranges as coverage checklist\n\n", slug, ctx2.repo)
	sb.WriteString(diffHeaderIndex(ctx2.dir + suffixFullDiff))
	sb.WriteString("\n## stat\n")
	for _, line := range splitLines(numstat) {
		fields := strings.Fields(line)
		if len(fields) != numStatFields {
			continue
		}
		fmt.Fprintf(&sb, "%s (+%s/-%s)\n", fields[2], fields[0], fields[1])
	}
	sb.WriteString("\n## coverage manifest\n")
	fmt.Fprintf(&sb, "files changed: %d | files with diff hunks: %d\n", countNonEmptyLines(listed), len(withHunks))
	omitted = splitLines(withoutExcluded(ctx2, strings.Join(omitted, "\n")))
	if len(omitted) > 0 {
		sb.WriteString("omitted (no hunks — binary, renamed without changes, or mode-only):\n")
		for _, p := range omitted {
			sb.WriteString("- " + p + newline)
		}
	} else {
		sb.WriteString("omitted: (none)\n")
	}
	return atomic.WriteFile(ctx2.dir+"/toc.txt", []byte(sb.String()+exclusionTOC(ctx2)))
}

// omittedLocal owns the local omitted computation: file_list paths absent
// from the hunked set (blank lines skipped).
func omittedLocal(listed string, withHunks []string) []string {
	inHunks := map[string]bool{}
	for _, p := range withHunks {
		inHunks[p] = true
	}
	var out []string
	for _, p := range splitLines(listed) {
		if p == "" {
			continue
		}
		if !inHunks[p] {
			out = append(out, p)
		}
	}
	return out
}

// writeSourceJSON owns the source.json writer: the local bundle record.
// The bundle patch identity rides along additively as patch_id and
// patch_id_kind, stamped from the identity just built over the bundle's
// own bytes; a null patch id reads null for the empty diff.
func writeSourceJSON(
	dir, repo string, mode *localMode, slug, diffSHA string,
	total, adds, dels int, toolVersion, model, now string, ident *identity.Identity,
) error {
	nullStr := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	modelVal := any(nil)
	if model != "" {
		modelVal = model
	}
	doc := jq.NewObj(
		keySchema, "1",
		keyKind, mode.kind,
		"repo", repo,
		"slug", slug,
		keyBaseRef, nullStr(mode.baseRef()),
		keyHeadRef, mode.headRef,
		keyBaseSHA, nullStr(mode.baseSHA),
		keyHeadSHA, nullStr(mode.headSHA),
		modeRange, nullStr(mode.rangeVal),
		"dirty", mode.dirty,
		"worktree_diff_sha256", nullStr(mode.worktreeDiffSHA),
		"content_tree", nullStr(mode.contentTree),
		"diff_sha256", diffSHA,
		"patch_id", core.Wire(ident.PatchID),
		"patch_id_kind", ident.PatchIDKind,
		keyFiles, total,
		keyAdditions, adds,
		keyDeletions, dels,
		"tool_version", toolVersion,
		"model", modelVal,
		"created_at", now,
	)
	if err := atomic.WriteFile(dir+"/source.json", []byte(jq.PrettyOrdered(doc))); err != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not write %s/source.json: %v", dir, err)}
	}
	return nil
}

// baseRef returns the mode's base ref ("" for non-branch modes).
func (m *localMode) baseRef() string {
	if m.kind != modeBranch {
		return ""
	}
	return m.rangeBaseRef()
}

// sha256Hex renders the lowercase hex SHA-256 of data.
func sha256Hex(path string) string {
	raw, err := noblock.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
