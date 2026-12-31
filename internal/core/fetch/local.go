package fetchcore

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/identity"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/provenance"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/reviewstate"
	"github.com/stainless-code/verdict/internal/shellquote"
)

func runLocalTail(ctx context.Context, ctx2 *fetchRunCtx, req *LocalRequest) (*core.FetchData, string, error) {
	r := ctx2.runner
	f := &req.Flags
	r.throwaway = f.RepoLayerRoot != ""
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

func localPolicy(
	ctx context.Context, ctx2 *fetchRunCtx, req *LocalRequest,
	f *LocalFlags, r *session, mode *localMode,
) error {
	controlsRoot := localGitRoot(req, f)
	if r.iso != nil {
		controlsRoot = r.iso.dir
	}
	if ref := resolveControls(ctx, ctx2, "", controlsRoot, mode.baseSHA, f.HeadControls, mode.kind == modeScan); ref != nil {
		if mode.emptyTree != "" && scanUnbornBranch(ctx, r) {
			return core.NoCommitRefusal(controls.CodeUnavailable) //nolint:wrapcheck // the typed refusal passes through unchanged
		}
		return ref
	}
	rc, ref := resolvePhaseOne(ctx2.env, req.SettingsPath, f.ChunkFlag)
	if ref != nil {
		return ref
	}
	ctx2.runCfg = rc
	rc.root = localGitRoot(req, f)
	warnNewerRules(r, rc.root, mode.baseSHA)
	warnOtherSettings(r, rc.root, mode.baseSHA)
	for _, warn := range rc.envWarns {
		r.Warn(warn)
	}
	r.privacy = rc.resolved.Privacy
	return nil
}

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

func localGitRoot(req *LocalRequest, f *LocalFlags) string {
	if f.RepoLayerRoot != "" {
		return f.RepoLayerRoot
	}
	return req.RepoRootPath()
}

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

func localBundleDir(root, slug string) (string, *core.RefusalError) {
	dir, ref := readcommon.ResolveBundleDir(root, "local-"+slug)
	if ref != nil {
		return "", ref
	}
	return dir, refuseSymlinkedBundleDir(root, dir)
}

func openLocalBundle(consent bool, dir string) *core.RefusalError {
	if ref := checkConsentedLedger(consent, dir); ref != nil {
		return ref
	}
	return clearStaleIncremental(dir)
}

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

func localPreviewDir(ctx2 *fetchRunCtx, req *LocalRequest, slug string) (string, *core.RefusalError) {
	if !ctx2.preview {
		return localBundleDir(req.RepoRootPath(), slug)
	}
	return ctx2.previewStage()
}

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

func localDiff(ctx context.Context, r *session, dir string, mode *localMode, paths []string) error {
	if err := captureState(ctx, r, mode, paths); err != nil {
		return err
	}
	nameWorktree(ctx, r, mode)
	diffRes, err := readLocalDiff(ctx, r, mode, paths)
	if werr := writeErrFile(dir+suffixDiffErr, diffRes.Stderr); werr != nil {
		return werr
	}
	if err != nil {
		return localDiffFail(dir, diffRes.Stderr, err)
	}
	if err := stateUnmoved(ctx, r, mode, paths); err != nil {
		return err
	}
	if err := requireAllShown(ctx, r, mode, paths, diffRes.Stdout); err != nil {
		return err
	}
	captureContentTree(ctx, r, mode)

	if werr := atomic.WriteFile(dir+suffixFullDiff, []byte(diffRes.Stdout)); werr != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(msgWriteFullDiff, dir, werr)}
	}
	return nil
}

func readLocalDiff(ctx context.Context, r *session, mode *localMode, paths []string) (core.Result, error) {
	if mode.shown != nil {
		return mode.shown.diff, mode.shown.err
	}
	diffArgs := append(mode.diffArgs(), paths...)
	if r.iso != nil {
		diffArgs = append([]string{gitCmdDiff, flagEverySubmodule, r.iso.base, r.iso.head}, paths...)
	}
	return r.git(ctx, diffArgs...)
}

func localDiffFail(dir, stderr string, err error) error {
	if _, over := errors.AsType[*core.OutputCappedError](err); over {
		stderr = err.Error() + "; review fewer files at a time with -- <paths>"
	}
	if ref := truncateEmpty(dir + suffixFullDiff); ref != nil {
		return ref
	}
	return &core.RefusalError{Code: "diff-failed", Message: core.Msgf("git diff failed: %s", headBytes(stderr, numExcerpt))}
}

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
		r.Warn(fmt.Sprintf("paths filter matched nothing: %s— bundle kept, but there is nothing in it to review", shown))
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
	mode.untracked = r.untracked
	if err := writeState(ctx, r, dir, mode); err != nil {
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
	fmt.Fprint(r.Human, core.Msgf("next: feed %s/procedure.md + "+
		"%s/source.json + %s%s%s to any agent; ask it to write %s/review.json\n",
		dir, dir, diffFeed(dir, chunkActive, fullDiffFile), impactFeed(dir, f.Index), contextFeed(dir), dir))
	return data, next, nil
}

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

func slugKeep(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-'
}

type localMode struct {
	kind        string
	baseSHA     string
	headSHA     string
	headRef     string
	rangeVal    string
	state       *reviewstate.State
	stateSHA    string
	contentTree string
	endsAt      string
	emptyTree   string
	shown       *shownChange
	options     []any
	untracked   []string
	dirty       bool
}

func (m *localMode) diffArgs() []string {
	switch m.kind {
	case modeStash:
		return []string{gitCmdDiff, flagEverySubmodule, m.baseSHA, m.headSHA}
	case modeRange:
		return []string{gitCmdDiff, flagEverySubmodule, m.baseSHA, m.headSHA}
	case modeBranch:
		return []string{gitCmdDiff, flagEverySubmodule, m.baseSHA, m.headSHA}
	case modeStaged:
		return append([]string{gitCmdDiff, flagEverySubmodule}, m.stagedRefs()...)
	default:
		return []string{gitCmdDiff, flagEverySubmodule, m.worktreeBase()}
	}
}

func (m *localMode) worktreeBase() string { return cmp.Or(m.emptyTree, gitHeadRef) }

func (m *localMode) stagedRefs() []string {
	return []string{isolationBase(m), m.headSHA}
}

func resolveLocalMode(ctx context.Context, s *session, f *LocalFlags, branch string) (localMode, error) {
	mode, err := selectLocalMode(ctx, s, f, branch)
	mode.options = fetchOptions(f)
	if err == nil && mode.kind == modeRange {
		mode.endsAt = readcommon.EndsElsewhere
		if s.gitLineOrEmpty(ctx, gitCmdRevParse, gitHeadRef) == mode.headSHA {
			mode.endsAt = readcommon.EndsAtHead
		}
	}
	return mode, err
}

// fetchOptions is what the caller asked to review, as fetch-local takes it.
func fetchOptions(f *LocalFlags) []any {
	options := []any{}
	switch {
	case f.HasStash:
		options = append(options, "--stash", f.StashN)
	case f.RangeSpec != "":
		options = append(options, "--range", f.RangeSpec)
	case f.BaseRef != "":
		options = append(options, "--base", f.BaseRef)
	case f.Staged:
		options = append(options, "--staged")
	}
	for _, path := range f.Scan {
		options = append(options, "--scan", path)
	}
	if f.Worktree {
		options = append(options, "--worktree")
	}
	if len(f.Paths) > 0 {
		options = append(options, pathspecSep)
	}
	for _, path := range f.Paths {
		options = append(options, path)
	}
	return options
}

func selectLocalMode(ctx context.Context, s *session, f *LocalFlags, branch string) (localMode, error) {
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

func scanUnbornRefusal(ctx context.Context, s *session) *core.RefusalError {
	branch, err := s.gitLine(ctx, "symbolic-ref", flagQuiet, gitHeadRef)
	if err != nil || branch == "" {
		return &core.RefusalError{
			Code:    CodeFetchFailed,
			Message: "could not resolve HEAD: --scan needs a commit to review against, or an unborn branch",
		}
	}
	res, rerr := s.run(ctx, gitCmdRevParse, flagVerify, flagQuiet, branch)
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
	if _, err := s.run(ctx, gitCmdRevParse, flagQuiet, flagVerify, stashRefPrefix+f.StashN+"}"); err != nil {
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
	return localMode{
		kind: modeBranch, baseSHA: mb, headSHA: head, headRef: headRef,
		rangeVal: f.BaseRef + "...HEAD", endsAt: readcommon.EndsAtHead,
	}, nil
}

func resolveStagedMode(ctx context.Context, s *session) (localMode, error) {
	mode := localMode{kind: modeStaged, headRef: keyIndex, rangeVal: "HEAD:index"}
	var err error
	if mode.headSHA, err = s.gitLine(ctx, "write-tree"); err != nil {
		return localMode{}, unwritableIndex(ctx, s, err)
	}
	return mode, mode.resolveBase(ctx, s)
}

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

func (m *localMode) resolveBase(ctx context.Context, s *session) error {
	if m.baseSHA = s.gitLineOrEmpty(ctx, gitCmdRevParse, gitHeadRef); m.baseSHA != "" {
		return nil
	}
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

func resolveRangeMode(ctx context.Context, s *session, spec string) (localMode, error) {
	if strings.Contains(spec, gitRange3) {
		return resolveThreeDot(ctx, s, spec)
	}
	return resolveTwoDot(ctx, s, spec)
}

func resolveThreeDot(ctx context.Context, s *session, spec string) (localMode, error) {
	ra, _, _ := strings.Cut(spec, gitRange3)
	_, rb, _ := strings.CutLast(spec, gitRange3)
	base, err := s.gitLine(ctx, gitCmdRevParse, flagVerify, ra)
	if err != nil {
		return localMode{}, &core.RefusalError{Code: codeBadRange, Message: core.Msgf("cannot resolve range base '%s'", ra)}
	}
	mb, err := s.gitLine(ctx, "merge-base", base, rb)
	if err != nil {
		return localMode{}, &core.RefusalError{Code: codeBadRange, Message: core.Msgf("no merge-base for '%s'", spec)}
	}
	head, err := s.gitLine(ctx, gitCmdRevParse, flagVerify, rb+commitSuffix)
	if err != nil {
		return localMode{}, &core.RefusalError{Code: codeBadRange, Message: core.Msgf("cannot resolve range head '%s'", rb)}
	}
	return localMode{kind: modeRange, baseSHA: mb, headSHA: head, headRef: rb, rangeVal: spec}, nil
}

func resolveTwoDot(ctx context.Context, s *session, spec string) (localMode, error) {
	ra, _, twoEnds := strings.Cut(spec, "..")
	base, err := s.gitLine(ctx, gitCmdRevParse, flagVerify, ra+commitSuffix)
	if err != nil {
		return localMode{}, &core.RefusalError{Code: codeBadRange, Message: core.Msgf("cannot resolve range base '%s'", ra)}
	}
	if !twoEnds {
		return localMode{}, oneCommitRefusal(ctx, s, spec, base)
	}
	_, rb, _ := strings.CutLast(spec, "..")
	head, err := s.gitLine(ctx, gitCmdRevParse, flagVerify, rb+commitSuffix)
	if err != nil {
		return localMode{}, &core.RefusalError{Code: codeBadRange, Message: core.Msgf("cannot resolve range head '%s'", rb)}
	}
	return localMode{kind: modeRange, baseSHA: base, headSHA: head, headRef: rb, rangeVal: spec}, nil
}

// oneCommitRefusal answers a --range that names one commit. Git would compare
// that commit with the files in the worktree, which is neither the commit
// itself nor a range, so the reader is given the two things it can mean.
func oneCommitRefusal(ctx context.Context, s *session, spec, commit string) error {
	alone := "--range " + shellquote.Arg(spec+"~1.."+spec) + " reviews that commit alone"
	says := alone
	if s.gitLineOrEmpty(ctx, gitCmdRevParse, flagQuiet, flagVerify, spec+"~1"+commitSuffix) == "" {
		says = "it is the first commit, so no range reviews it alone"
		if s.gitLineOrEmpty(ctx, gitCmdRevParse, "--is-shallow-repository") == "true" {
			says = "this clone is shallow and does not hold the commit before it, so run git fetch --deepen=1 " +
				"(or git fetch --unshallow); then " + alone
		}
	}
	// Nothing comes after the newest commit.
	if s.gitLineOrEmpty(ctx, gitCmdRevParse, gitHeadRef) != commit {
		says += "; --base " + shellquote.Arg(spec) + " reviews every commit after it"
	}
	return &core.RefusalError{Code: codeBadRange, Message: core.Msgf("--range takes two ends, and '%s' names one commit: %s", spec, says)}
}

func (s *session) gitLine(ctx context.Context, args ...string) (string, error) {
	res, err := s.run(ctx, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(res.Stdout, newline), nil
}

func (s *session) gitLineOrEmpty(ctx context.Context, args ...string) string {
	line, err := s.gitLine(ctx, args...)
	if err != nil {
		return ""
	}
	return line
}

func truncateEmpty(path string) *core.RefusalError {
	if err := atomic.WriteFile(path, []byte{}); err != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not write %s: %v", path, err)}
	}
	return nil
}

const (
	flagNameOnly  = "--name-only"
	flagNoRenames = "--no-renames"
	pathspecSep   = "--"
)

func localFileStats(ctx context.Context, s *session, mode *localMode, paths []string) (string, string) {
	if mode.shown != nil {
		return mode.shown.listed, mode.shown.numstat
	}
	refs := statRefs(s, mode)
	if len(paths) > 0 {
		refs = slices.Concat(refs, []string{pathspecSep}, paths)
	}
	return fileStats(ctx, s.git, refs)
}

func fileStats(ctx context.Context, read func(context.Context, ...string) (core.Result, error), refs []string) (string, string) {
	diff := func(opts ...string) (string, bool) {
		res, err := read(ctx, slices.Concat([]string{gitCmdDiff, flagEverySubmodule}, opts, refs)...)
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
		return []string{mode.baseSHA, mode.headSHA}
	}
	return []string{mode.worktreeBase()}
}

func (m *localMode) rangeBaseRef() string {
	if idx := strings.Index(m.rangeVal, gitRange3); idx >= 0 {
		return m.rangeVal[:idx]
	}
	return m.rangeVal
}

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

func hasNonEmptyLine(s string) bool {
	for _, line := range splitLines(s) {
		if line != "" {
			return true
		}
	}
	return false
}

func writeLocalUntrackedWarns(ctx context.Context, r *session, paths []string) {
	args := readcommon.UntrackedArgs
	if len(paths) > 0 {
		args = append(slices.Clone(args[:len(args)-1]), append([]string{pathspecSep}, paths...)...)
	}
	res, err := r.run(ctx, args...)
	if err != nil {
		return
	}
	kept := readcommon.UntrackedPaths(res.Stdout)
	r.untracked = kept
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
		reviewstate.SourceKey, nullStr(mode.stateSHA),
		"content_tree", nullStr(mode.contentTree),
		readcommon.KeyEndsAt, nullStr(mode.endsAt),
		readcommon.KeyFetchOptions, mode.options,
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
	if len(mode.untracked) > 0 {
		doc.Set(readcommon.FieldUntracked, readcommon.UntrackedRecord(mode.untracked))
	}
	if err := atomic.WriteFile(dir+"/source.json", []byte(jq.PrettyOrdered(doc))); err != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not write %s/source.json: %v", dir, err)}
	}
	return nil
}

func (m *localMode) baseRef() string {
	if m.kind != modeBranch {
		return ""
	}
	return m.rangeBaseRef()
}

func sha256Hex(path string) string {
	raw, err := noblock.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
