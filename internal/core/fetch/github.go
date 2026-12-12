package fetchcore

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storepath"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const cliFileCap = 100

const providerFileCeiling = 3000

// upstreamFileLimit is the host's own diff refusal threshold in files:
// diffs over this count are refused upstream, never rendered.
const upstreamFileLimit = 300

func runGitHub(
	ctx context.Context, ctx2 *fetchRunCtx, req *Request, f *Flags, budget *budgetState,
) (*core.FetchData, string, error) {
	r, dir, repo, pr := ctx2.runner, ctx2.dir, req.Repo, req.Pr
	if err := r.needTool("gh"); err != nil {
		return nil, "", err
	}
	if ref := githubFetch(ctx, ctx2, r, dir, repo, pr); ref != nil {
		return nil, "", ref
	}
	collectLinkedIssues(ctx, ctx2)
	if ref := resolveControls(ctx, ctx2, repo, req.RepoRootPath(), readcommon.PrField(dir, keyBaseSHA), f.HeadControls, false); ref != nil {
		return nil, "", ref
	}
	if ref := phaseTwoFiltered(ctx, ctx2, req, f, dir, budget); ref != nil {
		return nil, "", ref
	}
	if ref := resolveLensPacks(ctx2); ref != nil {
		return nil, "", ref
	}
	return githubTail(ctx, ctx2, req, f, dir, budget)
}

func githubTail(
	ctx context.Context, ctx2 *fetchRunCtx, req *Request, f *Flags, dir string, budget *budgetState,
) (*core.FetchData, string, error) {
	if ctx2.previewData != nil {
		return nil, "", nil
	}
	r := ctx2.runner
	fc := resolveFetchCap(r, ctx2.runCfg.resolved)
	chunkActive, ref := checkDiffSize(r, ctx2.runCfg.resolved, dir+suffixFullDiff, fc, f.ChunkFlag)
	if ref != nil {
		return nil, "", ref
	}
	chunkJSON, incBase, ref := githubBundle(ctx, ctx2, req, f, dir, req.Repo, req.Pr, fc, chunkActive)
	if ref != nil {
		return nil, "", ref
	}
	return fetchTail(ctx, ctx2, req, f, budget, &fc, chunkJSON, incBase)
}

func githubFetch(ctx context.Context, ctx2 *fetchRunCtx, r *session, dir, repo, pr string) error {
	if ref := githubView(ctx, r, dir, repo, pr); ref != nil {
		return ref
	}
	if ref := githubDiff(ctx, r, dir, repo, pr); ref != nil {
		return ref
	}
	return pageFileList(ctx, ctx2, dir, repo, pr)
}

const (
	ghTag  = "  gh: "
	gitTag = "  git: "
)

func githubView(ctx context.Context, r *session, dir, repo, pr string) *core.RefusalError {
	fmt.Fprint(r.Human, core.Msgf("» gh pr view %s#%s\n", repo, pr))
	viewRes, err := r.ghFetch(ctx, ghCmdPR, "view", pr, "--repo", repo,
		flagJSON, "number,title,body,baseRefName,headRefName,headRefOid,baseRefOid,author,labels,url,commits,"+
			"files,additions,deletions,isDraft,reviewDecision,state")
	fmt.Fprint(r.Human, untrusted.Passthrough(ghTag, viewRes.Stderr))
	if err != nil {
		if ref := truncateEmpty(dir + suffixPRJSON); ref != nil {
			return ref
		}
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(
			"gh pr view failed for %s#%s (auth? PR number?)", repo, pr)}
	}
	if werr := atomic.WriteFile(dir+suffixPRJSON, []byte(viewRes.Stdout)); werr != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not write %s/PR.json: %v", dir, werr)}
	}
	return nil
}

func githubDiff(ctx context.Context, r *session, dir, repo, pr string) *core.RefusalError {
	fmt.Fprint(r.Human, core.Msgf("» gh pr diff -> %s/full.diff\n", r.display(dir)))
	diffRes, err := r.ghFetch(ctx, ghCmdPR, gitCmdDiff, pr, "--repo", repo)
	fmt.Fprint(r.Human, untrusted.Passthrough(ghTag, diffRes.Stderr))
	if err != nil {
		return githubAPIDiff(ctx, r, dir, repo, pr, diffRes.Stderr)
	}
	if werr := atomic.WriteFile(dir+suffixFullDiff, []byte(diffRes.Stdout)); werr != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(msgWriteFullDiff, dir, werr)}
	}
	return nil
}

func githubAPIDiff(ctx context.Context, r *session, dir, repo, pr, cliStderr string) *core.RefusalError {
	fmt.Fprintln(r.Human, "gh pr diff failed, trying API diff")
	apiRes, apiErr := r.ghFetch(ctx, ghCmdAPI, apiReposPrefix+repo+"/pulls/"+pr, flagH, "Accept: application/vnd.github.diff")
	fmt.Fprint(r.Human, untrusted.Passthrough(ghTag, apiRes.Stderr))
	if apiErr != nil {
		if ref := truncateEmpty(dir + suffixFullDiff); ref != nil {
			return ref
		}
		if upErr := upstreamDiffRefusal(cliStderr + newline + apiRes.Stderr); upErr != nil {
			return upErr
		}
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(
			"could not fetch diff for %s#%s via CLI or API", repo, pr)}
	}
	if werr := atomic.WriteFile(dir+suffixFullDiff, []byte(apiRes.Stdout)); werr != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(msgWriteFullDiff, dir, werr)}
	}
	return nil
}

func githubBundle(
	ctx context.Context, ctx2 *fetchRunCtx, _ *Request, f *Flags,
	dir, repo, pr string, fc fetchCap, chunkActive bool,
) (any, string, error) {
	r := ctx2.runner
	if herr := buildHunksTSV(dir+suffixFullDiff, dir+suffixHunksTSV); herr != nil {
		return nil, "", herr
	}
	if _, err := writeIdentityFile(ctx, r.commander, dir,
		readcommon.PrField(dir, keyHeadSHA), readcommon.PrField(dir, keyBaseSHA)); err != nil {
		return nil, "", err
	}
	if err := writeGitHubTOC(ctx, ctx2); err != nil {
		return nil, "", err
	}
	if ref := githubMiddle(ctx, ctx2, dir, repo, pr); ref != nil {
		return nil, "", ref
	}
	headSHA := readcommon.PrField(dir, keyHeadSHA)
	chunkJSON, ref := maybeWriteChunks(
		r.Diag, dir, fc.maxBytes, chunkActive, groupLimits(ctx2.runCfg.resolved, f.ChunkFlag), headSHA,
		readcommon.PrField(dir, keyBaseSHA), fc.source, r.privacy.Exclusions,
	)
	if ref != nil {
		return nil, "", ref
	}
	incBase, ref := githubIncremental(ctx, r, dir, repo, f)
	if ref != nil {
		return nil, "", ref
	}
	return chunkJSON, incBase, nil
}

func githubMiddle(ctx context.Context, ctx2 *fetchRunCtx, dir, repo, pr string) error {
	r := ctx2.runner
	if ref := emitContext(ctx2); ref != nil {
		return ref
	}
	if err := ensureStore(dir); err != nil {
		return err
	}
	extra := prExtraPaths(dir + suffixPRJSON)
	if ref := writeSensitiveManifest(r, dir, extra); ref != nil {
		return ref
	}
	writeKBRecall(ctx2, dir, extra)
	writeRevertsNote(ctx2, dir, extra)
	writeLensBodies(ctx2, extra)
	if ref := githubReviews(ctx, r, dir, repo, pr); ref != nil {
		return ref
	}
	return nil
}

func githubReviews(ctx context.Context, r *session, dir, repo, pr string) *core.RefusalError {
	fmt.Fprintln(r.Human, "» reviews + inline comments")
	truncated := false
	reviewsBody := emptyJSONArray
	if res, err := r.ghFetch(ctx, ghCmdAPI, apiReposPrefix+repo+"/pulls/"+pr+"/reviews", flagPaginate); err == nil {
		reviewsBody = res.Stdout
	} else {
		truncated = true
		r.Warn("github review read failed — reviews.json is empty; re-fetch after confirming gh auth")
	}
	if werr := atomic.WriteFile(dir+suffixReviewsJSON, []byte(reviewsBody)); werr != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(msgWriteReviews, dir, werr)}
	}
	inlineOK, ref := githubInline(ctx, r, dir, repo, pr)
	if ref != nil {
		return ref
	}
	if !inlineOK {
		truncated = true
	}
	feed, feedTruncated, feedErr := githubThreadFeed(ctx, r, repo, pr)
	threadWarning(r, providerGitHub, feed, feedTruncated, feedErr)
	return writeThreadsJSON(dir, providerGitHub, pr, readcommon.PrField(dir, keyHeadSHA), r.nowUTC(),
		truncated || feedTruncated, feed)
}

func githubInline(ctx context.Context, r *session, dir, repo, pr string) (bool, *core.RefusalError) {
	body, readOK := emptyJSONArray, true
	if res, err := r.ghFetch(ctx, ghCmdAPI, apiReposPrefix+repo+"/pulls/"+pr+"/comments", flagPaginate); err == nil {
		body = res.Stdout
	} else {
		readOK = false
		r.Warn("github inline-comment read failed — inline.json is empty; re-fetch after confirming gh auth")
	}
	if werr := atomic.WriteFile(dir+suffixInlineJSON, []byte(body)); werr != nil {
		return false, &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(msgWriteInline, dir, werr)}
	}
	if !readOK {
		return false, nil
	}
	return true, writeSelected(ctx, r, dir, repo, pr, body)
}

func clearStaleIncremental(dir string) *core.RefusalError {
	_ = storepath.Remove(dir + suffixIncrementalNote)
	err := storepath.Remove(dir + suffixIncremental)
	if err == nil || os.IsNotExist(err) {
		return nil
	}
	return &core.RefusalError{
		Code:    CodeFetchFailed,
		Message: core.Msgf("could not clear %s%s: %v", dir, suffixIncremental, err),
	}
}

func githubIncremental(ctx context.Context, r *session, dir, repo string, f *Flags) (string, error) {
	incBase := nullStr
	if !f.HasBase || f.BaseSHA == "" {
		if ref := clearStaleIncremental(dir); ref != nil {
			return incBase, ref
		}
		return incBase, nil
	}
	headSHA := readcommon.PrField(dir, keyHeadSHA)
	fmt.Fprint(r.Human, core.Msgf("» compare %s...%s -> %s/incremental.diff\n", f.BaseSHA, headSHA, r.display(dir)))
	res, err := r.ghFetch(ctx, ghCmdAPI, apiReposPrefix+repo+"/compare/"+f.BaseSHA+gitRange3+headSHA,
		flagH, "Accept: application/vnd.github.diff")
	if err != nil {
		return incBase, githubIncrementalFail(r, dir, res.Stderr)
	}
	if werr := writeErrFile(dir+"/.compare.err", ""); werr != nil {
		return incBase, werr
	}
	if werr := atomic.WriteFile(dir+suffixIncremental, []byte(res.Stdout)); werr != nil {
		return incBase, &core.RefusalError{
			Code:    CodeFetchFailed,
			Message: core.Msgf("could not write %s%s: %v", dir, suffixIncremental, werr),
		}
	}
	return f.BaseSHA, nil
}

func githubIncrementalFail(r *session, dir, stderr string) error {
	if werr := writeErrFile(dir+"/.compare.err", stderr); werr != nil {
		return werr
	}
	if nref := writeIncrementalNote(r, dir, stderr); nref != nil {
		return nref
	}
	return nil
}

func writeIncrementalNote(r *session, dir, reason string) *core.RefusalError {
	head := reason
	if len(head) > compareErrHeadBytes {
		head = head[:compareErrHeadBytes]
	}
	note := "incrementalUnavailable: " + strings.TrimRight(head, newline)
	if werr := atomic.WriteFile(dir+"/incremental.diff.note", []byte(note+newline)); werr != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not write %s/incremental.diff.note: %v", dir, werr)}
	}
	fmt.Fprintln(r.Human, core.Msgf("incrementalUnavailable: %s", strings.TrimRight(head, newline)))
	_ = storepath.Remove(dir + "/incremental.diff")
	return nil
}

func writeGitHubTOC(ctx context.Context, ctx2 *fetchRunCtx) error {
	total, statLines := githubStat(ctx, ctx2)
	withHunks, derr := diffFiles(ctx2.dir+suffixFullDiff, ctx2.dir)
	if derr != nil {
		return derr
	}
	listed := prFilePaths(ctx2.dir + suffixPRJSON)
	omitted := omittedPaths(listed, withHunks)
	return writeTocRolesGitHub(ctx2, total, statLines, withHunks, omitted)
}

func githubStat(ctx context.Context, ctx2 *fetchRunCtx) (string, []string) {
	total := "?"
	if raw, err := noblock.ReadFile(ctx2.dir + suffixPRJSON); err == nil {
		if doc, derr := jq.Decode(raw); derr == nil {
			if m, ok := jq.AsMap(doc); ok {
				total = strconv.Itoa(len(jq.Elements(m[keyFiles])))
			}
		} else {
			total = "?"
		}
	}
	res, err := ctx2.runner.ghFetch(ctx, ghCmdPR, "view", ctx2.pr, "--repo", ctx2.repo,
		flagJSON, keyFiles, "--jq", `.files[] | "\(.path) (+\(.additions)/-\(.deletions))"`)
	if err != nil {
		return total, nil
	}
	lines := append([]string{}, splitLines(res.Stdout)...)
	return total, lines
}

func fetchPrepare(ctx2 *fetchRunCtx, req *Request, f *Flags) (*budgetState, string, error) {
	rc, ref := resolvePhaseOne(ctx2.env, req.SettingsPath, f.ChunkFlag)
	if ref != nil {
		return nil, "", ref
	}
	if _, err := measuredUsage(ctx2.runner); err != nil {
		return nil, "", err
	}
	ctx2.runCfg = rc
	rc.root = req.RepoRootPath()
	rc.optional = f.NoRepoLayer
	for _, warn := range rc.envWarns {
		ctx2.runner.Warn(warn)
	}
	ctx2.runner.privacy = rc.resolved.Privacy
	budget := budgetState{}
	dir, ref := bundleStageDir(ctx2, req)
	if ref != nil {
		return nil, "", ref
	}
	ctx2.dir = dir
	if ref := checkConsentedLedger(f.BudgetConsent, dir); ref != nil {
		return nil, "", ref
	}
	if ref := clearNonDeltaDelta(dir, f); ref != nil {
		return nil, "", ref
	}
	if ref := dropOldEvidence(ctx2); ref != nil {
		return nil, "", ref
	}
	return &budget, dir, nil
}

func clearNonDeltaDelta(dir string, f *Flags) *core.RefusalError {
	if f.HasBase && f.BaseSHA != "" {
		return nil
	}
	return clearStaleIncremental(dir)
}

func bundleStageDir(ctx2 *fetchRunCtx, req *Request) (string, *core.RefusalError) {
	if ctx2.preview {
		scratch, ref := previewScratch()
		if ref != nil {
			return "", ref
		}
		ctx2.scratch = scratch
		return scratch, nil
	}
	dir, ref := readcommon.ResolveBundleDir(req.RepoRootPath(), req.Pr)
	if ref != nil {
		return "", ref
	}
	if ref := ctx2.claimBundleDir(req.RepoRootPath(), dir); ref != nil {
		return "", ref
	}
	return dir, ensureBundleState(req.RepoRootPath())
}

func phaseTwo(
	ctx context.Context, ctx2 *fetchRunCtx, req *Request, f *Flags,
	dir string, budget *budgetState,
) *core.RefusalError {
	baseSHA := readcommon.PrField(dir, keyBaseSHA)
	if ref := ctx2.runCfg.resolvePhaseTwo(
		ctx, ctx2.runner.commander, req.Repo, baseSHA, f.ChunkFlag, diffInputs(dir), req.SettingsPath,
	); ref != nil {
		return ref
	}
	resolved := ctx2.runCfg.resolved
	ctx2.runner.privacy = resolved.Privacy
	if budget == nil {
		return nil
	}
	*budget = resolveBudget(ctx2.runner, resolved)
	if ctx2.preview {
		return nil
	}
	if gateErr := budgetGate(ctx2.runner, budget, resolved, f.BudgetConsent); gateErr != nil {
		return budgetRefusal(gateErr)
	}
	return nil
}

func prExtraPaths(prJSON string) string {
	raw, err := noblock.ReadFile(prJSON)
	if err != nil {
		return ""
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return ""
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return ""
	}
	var out []string
	for _, f := range jq.Elements(m[keyFiles]) {
		out = append(out, extraPathsOf(f)...)
	}
	return strings.Join(out, newline)
}

func extraPathsOf(f any) []string {
	fm, ok := f.(map[string]any)
	if !ok {
		return nil
	}
	out := []string{jq.R(fm[keyPath])}
	if prev, has := fm["previous_filename"]; has && prev != nil {
		out = append(out, jq.R(prev))
	}
	return out
}

var upstreamRefusalRe = regexp.MustCompile(`(?i)too large|not rendered|300 files?|maximum.*?files?`)

func upstreamDiffRefusal(combined string) *core.RefusalError {
	if !upstreamRefusalRe.MatchString(combined) {
		return nil
	}
	return &core.RefusalError{Code: "upstream-diff-too-large", Message: core.Msgf(
		"upstream refused the diff over %d files (host will not render it) — re-fetch narrowed to a range "+
			"via --base-sha/--since, or narrow with a paths filter, then re-run", upstreamFileLimit)}
}
