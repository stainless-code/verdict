package fetchcore

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

func fetchGitHubPublic(ctx context.Context, ctx2 *fetchRunCtx, req *Request) error {
	r, dir, repo, pr := ctx2.runner, ctx2.dir, req.Repo, req.Pr
	if err := r.needTool(binCurl); err != nil {
		return err
	}
	pull := publicPullPath(repo, pr)
	meta, err := publicMeta(ctx, r, dir, repo, pr, pull)
	if err != nil {
		return err
	}
	if err := publicDiff(ctx, r, dir, pull); err != nil {
		return err
	}
	files, truncated, ref := publicFiles(ctx, r, dir, pull)
	if ref != nil {
		return ref
	}
	if ref := publicLists(ctx, r, dir, pull); ref != nil {
		return ref
	}
	publicThreads(r, dir, pr, publicHeadSHA(meta))
	doc, normErr := normalizeGitHubPublic(meta, files, truncated)
	return writePRJSON(dir, "GitHub PR", pr, doc, normErr)
}

func publicPullPath(repo, pr string) string {
	return publicAPIHost + apiReposPrefix + repo + "/pulls/" + pr
}

func publicMeta(ctx context.Context, r *session, dir, repo, pr, pull string) (string, error) {
	fmt.Fprint(r.Human, core.Msgf("» public API: %s#%s (no gh login)\n", repo, pr))
	res, err := r.curlPublic(ctx, flagCurlPublicFail, pull)
	if werr := writeErrFile(dir+suffixMetaErr, res.Stderr); werr != nil {
		return "", werr
	}
	if err != nil {
		if ref := canceledRead(ctx); ref != nil {
			return "", ref
		}
		return "", publicRefusal(publicFailureText(res), "GitHub PR")
	}
	return res.Stdout, nil
}

func publicDiff(ctx context.Context, r *session, dir, pull string) error {
	fmt.Fprint(r.Human, core.Msgf("» public API: diff -> %s/full.diff\n", r.display(dir)))
	res, err := r.curlPublic(ctx, flagCurlPublicFail, flagH, publicDiffAccept, pull)
	if werr := writeErrFile(dir+suffixDiffErr, res.Stderr); werr != nil {
		return werr
	}
	if err != nil {
		return publicDiffFailure(ctx, dir, res)
	}
	if werr := atomic.WriteFile(dir+suffixFullDiff, []byte(res.Stdout)); werr != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(msgWriteFullDiff, dir, werr)}
	}
	return nil
}

func publicDiffFailure(ctx context.Context, dir string, res core.Result) *core.RefusalError {
	if ref := canceledRead(ctx); ref != nil {
		return ref
	}
	if ref := truncateEmpty(dir + suffixFullDiff); ref != nil {
		return ref
	}
	if ref := upstreamDiffRefusal(res.Stderr); ref != nil {
		return ref
	}
	return publicRefusal(publicFailureText(res), "GitHub diff")
}

func publicFailureText(res core.Result) string {
	stderr := strings.TrimSpace(res.Stderr)
	stdout := strings.TrimSpace(res.Stdout)
	switch {
	case stderr == "":
		return stdout
	case stdout == "":
		return stderr
	default:
		return stderr + "\n" + stdout
	}
}

func canceledRead(ctx context.Context) *core.RefusalError {
	if ctx.Err() == nil {
		return nil
	}
	return &core.RefusalError{Code: codeCanceled, Message: msgCanceledFetch}
}

func publicRefusal(stderr, what string) *core.RefusalError {
	head := headBytes(stderr, numExcerpt)
	switch {
	case rateLimited(stderr):
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(
			"%s read failed over the public API: %s (anonymous reads are capped at %d requests/hour — "+
				"run 'gh auth login' or wait, then re-run)",
			what, head, publicRateLimit)}
	case notFound(stderr):
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(
			"%s read failed over the public API: %s (the pull request is missing or private — "+
				"check the URL, or run 'gh auth login' for a private one)", what, head)}
	default:
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(
			"%s read failed over the public API: %s", what, head)}
	}
}

func rateLimited(stderr string) bool {
	lower := strings.ToLower(stderr)
	return strings.Contains(lower, " 403") || strings.Contains(lower, "(403)") ||
		strings.Contains(lower, " 429") || strings.Contains(lower, "(429)") ||
		strings.Contains(lower, "rate limit")
}

func notFound(stderr string) bool {
	lower := strings.ToLower(stderr)
	return strings.Contains(lower, " 404") || strings.Contains(lower, "(404)")
}

func publicFiles(ctx context.Context, r *session, dir, pull string) ([]any, bool, *core.RefusalError) {
	files, truncated, ref := collectFilePages(ctx, r, pull)
	if ref != nil {
		return nil, false, ref
	}
	rows := fileRows(files, func(m map[string]any) *jq.Obj { return entryFileRow(m, keyFilename) })
	writePublicFilesource(r, dir, rows, truncated)
	return rows, truncated, nil
}

func collectFilePages(ctx context.Context, r *session, pull string) ([]any, bool, *core.RefusalError) {
	var files []any
	truncated := false
	for page := 1; page <= providerMaxPages; page++ {
		entries, done, incomplete, ref := publicFilePage(ctx, r, pull, page)
		if ref != nil {
			return nil, false, ref
		}
		files = append(files, entries...)
		truncated = truncated || incomplete
		if pageDone(done, len(files)) {
			return files, truncated || !done, nil
		}
	}
	return files, true, nil
}

func pageDone(done bool, read int) bool {
	return done || read >= providerFileCeiling
}

func publicFilePage(
	ctx context.Context, r *session, pull string, page int,
) (entries []any, done, incomplete bool, ref *core.RefusalError) {
	res, err := r.curlPublic(ctx, flagCurlPublicFail, publicPageURL(pull+publicFilesPath, page))
	if err != nil {
		if ref := canceledRead(ctx); ref != nil {
			return nil, true, false, ref
		}
		r.Warn(fmt.Sprintf("public API: file list page %d failed (%s) — the checklist may be incomplete",
			page, headBytes(res.Stderr, numExcerptShort)))
		return nil, true, true, nil
	}
	entries, derr := jsonArray(res.Stdout)
	if derr != nil {
		r.Warn(fmt.Sprintf("public API: file list page %d is unreadable (%s) — the checklist may be incomplete",
			page, headBytes(derr.Error(), numExcerptShort)))
		return nil, true, true, nil
	}
	return entries, len(entries) < publicPerPage, false, nil
}

func writePublicFilesource(r *session, dir string, files []any, truncated bool) {
	note := jq.NewObj(
		keySource, publicFilesSource,
		"per_page", publicPerPage,
		"provider_ceiling", providerFileCeiling,
		"count", len(files),
	)
	core.ScanCut(truncated, len(files)).Apply(note)
	if err := atomic.WriteFile(dir+publicFilesourceFile, []byte(jq.PrettyOrdered(note))); err != nil {
		r.Warn(fmt.Sprintf("public API: could not write %s%s: %v", r.display(dir), publicFilesourceFile, err))
	}
}

func publicLists(ctx context.Context, r *session, dir, pull string) *core.RefusalError {
	for _, list := range []struct {
		path string
		url  string
	}{
		{suffixReviewsJSON, pull + publicReviewsPath},
		{suffixInlineJSON, pull + publicCommentsPath},
	} {
		body, ref := publicListBody(ctx, r, list.url)
		if ref != nil {
			return ref
		}
		if err := atomic.WriteFile(dir+list.path, []byte(body)); err != nil {
			r.Warn(fmt.Sprintf("public API: could not write %s%s: %v", r.display(dir), list.path, err))
		}
	}
	return nil
}

func publicListBody(ctx context.Context, r *session, resource string) (string, *core.RefusalError) {
	var items []any
	for page := 1; page <= providerMaxPages; page++ {
		entries, done, ref := publicListPage(ctx, r, resource, page)
		if ref != nil {
			return "", ref
		}
		items = append(items, entries...)
		if done {
			return prettyList(items), nil
		}
	}
	r.Warn(fmt.Sprintf("public API: %s is longer than %d pages — the list is incomplete",
		resource, providerMaxPages))
	return prettyList(items), nil
}

func prettyList(items []any) string {
	if items == nil {
		items = []any{}
	}
	return jq.Pretty(items)
}

func publicListPage(
	ctx context.Context, r *session, resource string, page int,
) (entries []any, done bool, ref *core.RefusalError) {
	res, err := r.curlPublic(ctx, flagCurlPublicFail, publicPageURL(resource, page))
	if err != nil {
		if ref := canceledRead(ctx); ref != nil {
			return nil, true, ref
		}
		r.Warn(fmt.Sprintf("public API: %s page %d failed (%s) — the list is incomplete",
			resource, page, headBytes(res.Stderr, numExcerptShort)))
		return nil, true, nil
	}
	entries, derr := jsonArray(res.Stdout)
	if derr != nil {
		r.Warn(fmt.Sprintf("public API: %s page %d is unreadable (%s) — the list is incomplete",
			resource, page, headBytes(derr.Error(), numExcerptShort)))
		return nil, true, nil
	}
	return entries, len(entries) < publicPerPage, nil
}

func publicThreads(r *session, dir, pr, head string) {
	r.Warn(msgPublicThreads)
	if ref := writeThreadsJSON(dir, providerGitHub, pr, head, r.nowUTC(), true, nil); ref != nil {
		r.Warn("public API: could not record threads.json: " + ref.Message)
	}
}

func publicPageURL(resource string, page int) string {
	return resource + "?per_page=" + strconv.Itoa(publicPerPage) + "&page=" + strconv.Itoa(page)
}

func normalizeGitHubPublic(metaRaw string, files []any, truncated bool) (*jq.Obj, error) {
	meta, err := normDoc(metaRaw)
	if err != nil {
		return nil, err
	}
	if err := publicMetaShape(meta); err != nil {
		return nil, err
	}
	base, head := nestedMap(meta, publicKeyBase), nestedMap(meta, publicKeyHead)
	doc := buildPR(&prSpec{
		Provider: providerGitHub,
		Number:   firstPresent(meta[keyNumber], meta["id"]),
		Title:    normStr(meta, keyTitle),
		Body:     normStr(meta, keyBody),
		BaseRef:  normStr(base, "ref"),
		HeadRef:  normStr(head, "ref"),
		BaseSHA:  normStr(base, publicKeySHA),
		HeadSHA:  normStr(head, publicKeySHA),
		Author:   normStr(nestedMap(meta, "user"), keyLogin),
		Labels:   prLabels(meta[keyLabels]),
		URL:      normStr(meta, "html_url"),
		State:    publicState(meta),
		Draft:    meta[keyDraft],
		Files:    files,
	})
	core.ScanCut(truncated, len(files)).Apply(doc)
	return doc, nil
}

const (
	publicKeyBase = "base"
	publicKeyHead = "head"
	publicKeySHA  = "sha"
)

func publicMetaShape(meta map[string]any) error {
	if n, ok := jq.IntOf(meta[keyNumber]); !ok || n <= 0 {
		return internalErrorf("the public API answered no pull-request number")
	}
	for _, side := range []string{publicKeyBase, publicKeyHead} {
		if normStr(nestedMap(meta, side), publicKeySHA) == "" {
			return internalErrorf("the public API answered no %s commit", side)
		}
	}
	return nil
}

// publicState folds a public PR document to its state. The list endpoint says
// "closed" for a merged pull request and carries the fact in `merged`, so the
// flag decides first: reading `state` alone would call every merged PR closed.
func publicState(meta map[string]any) string {
	if merged, ok := meta["merged"].(bool); ok && merged {
		return stateMerged
	}
	return providerState(providerGitHub, normStr(meta, keyState))
}

func publicHeadSHA(metaRaw string) string {
	doc, err := jq.Decode([]byte(metaRaw))
	if err != nil {
		return ""
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return ""
	}
	return normStr(nestedMap(m, publicKeyHead), publicKeySHA)
}
