package fetchcore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"

	"github.com/stainless-code/verdict/internal/azure"
	"github.com/stainless-code/verdict/internal/bitbucket"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// ThreadsRequest carries one threads refresh invocation.
//
//nolint:govet // field order documents the request grammar
type ThreadsRequest struct {
	Threads  []string `json:"thread,omitempty"`
	Warnings []string
	Provider string `enum:"github|gitlab|gitcafe|forgejo|bitbucket|azure"`
	core.ReadRequest
	Resolve bool `json:"resolve,omitempty"`
	DryRun  bool `json:"dryRun,omitempty"`
}

// ThreadsResponse carries the refresh outcome.
type ThreadsResponse struct {
	Data     *ThreadsData
	Resolve  *ThreadsResolveData
	Repo     string
	Pr       string
	At       string
	Next     string
	Warnings []string
}

// ThreadsData is the threads verb's --json data profile.
type ThreadsData struct {
	Receipt   *core.Truncation `json:"-"`
	Dir       string           `json:"dir"`
	File      string           `json:"file"`
	Provider  string           `json:"provider"`
	HeadSHA   string           `json:"head_sha"`
	FetchedAt string           `json:"fetched_at"`
	Truncated bool             `json:"truncated,omitempty" receipt:"true"`
	Threads   int              `json:"threads"`
	Open      int              `json:"open"`
	Outdated  int              `json:"outdated"`
	Verdict   int              `json:"verdict"`
}

// Wire renders the profile in published wire order.
func (d *ThreadsData) Wire() *jq.Obj {
	receipt := d.Receipt
	if receipt == nil {
		receipt = core.ScanCut(d.Truncated, d.Threads)
	}
	return receipt.Apply(jq.NewObj(
		"dir", d.Dir,
		"file", d.File,
		"provider", d.Provider,
		"head_sha", d.HeadSHA,
		"fetched_at", d.FetchedAt,
		"threads", d.Threads,
		"open", d.Open,
		"outdated", d.Outdated,
		"verdict", d.Verdict,
	))
}

type threadsRun struct {
	req      *ThreadsRequest
	warnings []string
}

func (st *threadsRun) openBundle() (string, *core.RefusalError) {
	dir, ref := readcommon.ResolveBundleDir(st.req.RepoRootPath(), st.req.Pr)
	if ref != nil {
		return "", st.withWarnings(ref)
	}
	if !fileExists(dir + suffixPRJSON) {
		return "", st.withWarnings(&core.RefusalError{
			Code:    CodeFetchFailed,
			Message: core.Msgf("missing %s/PR.json (fetch the PR first)", dir),
		})
	}
	return dir, nil
}

// RunThreads executes `threads <owner/repo> <pr> [--provider <name>]`.
func RunThreads(ctx context.Context, req *ThreadsRequest) (*ThreadsResponse, *core.RefusalError) {
	st := &threadsRun{req: req, warnings: append([]string{}, req.Warnings...)}
	if ctx.Err() != nil {
		return nil, st.withWarnings(&core.RefusalError{Code: codeCanceled, Message: "canceled before threads completed"})
	}
	if req.Resolve {
		return st.resolve(ctx)
	}
	dir, ref := st.openBundle()
	if ref != nil {
		return nil, ref
	}
	provider, ref := st.selectProvider(ctx, dir)
	if ref != nil {
		return nil, ref
	}
	s, ref := st.session()
	if ref != nil {
		return nil, ref
	}
	head := readcommon.PrField(dir, keyHeadSHA)
	feed, truncated, ref := st.read(ctx, s, dir, provider, head)
	if ref != nil {
		return nil, ref
	}
	data, ref := st.write(dir, provider, head, truncated, feed)
	if ref != nil {
		return nil, ref
	}
	next := threadsNext(data.Open)
	st.human(core.Msgf("next: %s", next))
	return &ThreadsResponse{
		Repo: req.Repo, Pr: req.Pr, At: data.FetchedAt, Next: next,
		Warnings: st.warnings, Data: data,
	}, nil
}

func (st *threadsRun) read(
	ctx context.Context, s *session, dir, provider, head string,
) ([]threadscore.Thread, bool, *core.RefusalError) {
	feed, truncated, err := readThreadsSource(ctx, s, st.req, provider, head)
	if err != nil {
		if ref, ok := asRefusal(err); ok {
			return nil, true, st.withWarnings(ref)
		}
		return nil, true, st.withWarnings(&core.RefusalError{
			Code:    codeThreadsFailed,
			Message: core.Msgf("could not read live threads for %s#%s: %v", st.req.Repo, st.req.Pr, err),
		})
	}
	if len(feed) == 0 && (truncated || threadscore.CountFile(dir+suffixThreadsJSON) > 0) {
		return nil, true, st.withWarnings(&core.RefusalError{
			Code: codeThreadsFailed,
			Message: core.Msgf("could not read live threads for %s#%s; existing threads.json kept (never silently emptied)",
				st.req.Repo, st.req.Pr),
		})
	}
	if truncated {
		st.warn(provider + " thread read was incomplete — threads.json may under-cover prior feedback")
	}
	return feed, truncated, nil
}

func (st *threadsRun) write(
	dir, provider, head string, truncated bool, feed []threadscore.Thread,
) (*ThreadsData, *core.RefusalError) {
	at := st.req.TimeUTC()
	if ref := writeThreadsJSON(dir, provider, st.req.Pr, head, at, truncated, feed); ref != nil {
		return nil, st.withWarnings(ref)
	}
	data := summarizeThreads(dir, provider, head, at, truncated, feed)
	st.human(core.Msgf("» %s threads -> %s/threads.json", provider, dir))
	st.human(core.Msgf("done: %d threads (%d open, %d outdated) -> %s/threads.json",
		data.Threads, data.Open, data.Outdated, dir))
	return data, nil
}

func summarizeThreads(
	dir, provider, head, at string, truncated bool, feed []threadscore.Thread,
) *ThreadsData {
	data := &ThreadsData{
		Dir: dir, File: dir + suffixThreadsJSON, Provider: provider,
		HeadSHA: head, FetchedAt: at, Truncated: truncated, Threads: len(feed),
		Receipt: core.ScanCut(truncated, len(feed)),
	}
	for i := range feed {
		if !feed[i].Resolved {
			data.Open++
		}
		if feed[i].Outdated {
			data.Outdated++
		}
		if feed[i].AuthorKind == threadscore.AuthorVerdict {
			data.Verdict++
		}
	}
	return data
}

func threadsNext(open int) string {
	if open == 0 {
		return "no open threads — merge readiness no longer waits on review feedback"
	}
	return "address open threads with prompts/address-reviews.md"
}

func threadsProvider(provider string) string {
	if provider == "" {
		return providerGitHub
	}
	switch provider {
	case providerGitHub, providerGitLab, providerGitCafe, providerForgejo, providerBitbucket, providerAzure:
		return provider
	default:
		return ""
	}
}

func readThreadsSource(
	ctx context.Context, s *session, req *ThreadsRequest, provider, head string,
) ([]threadscore.Thread, bool, error) {
	switch provider {
	case providerGitHub:
		return githubThreadFeed(ctx, s, req.Repo, req.Pr)
	case providerGitLab:
		pid, err := gitlabProjectID(ctx, s, req.Repo)
		if err != nil {
			return nil, true, err
		}
		return gitlabDiscussionFeed(ctx, s, pid, req.Pr, head)
	case providerGitCafe:
		return cafeThreadFeed(ctx, s, req.Repo, req.Pr)
	case providerForgejo:
		return forgejoThreadFeed(ctx, s, req.Repo, req.Pr, head)
	case providerBitbucket:
		return bitbucketThreadFeed(ctx, s, req.Repo, req.Pr)
	case providerAzure:
		return azureThreadFeed(ctx, s, req.Repo, req.Pr)
	default:
		return nil, true, internalErrorf("unknown provider %q", provider)
	}
}

func cafeThreadFeed(ctx context.Context, s *session, repo, pr string) ([]threadscore.Thread, bool, error) {
	revs, revTruncated, revErr := fetchCafePages(cafeReviewsPage(ctx, s, repo, pr))
	cmts, cmtTruncated, cmtErr := fetchCafePages(cafeCommentsPage(ctx, s, repo, pr))
	feed := threadscore.FromGitCafe(decodeThreadPayload(revs), decodeThreadPayload(cmts))
	if len(feed) == 0 && (revErr != nil || cmtErr != nil) {
		return nil, true, internalErrorf("gitcafe thread read failed: %v", errors.Join(revErr, cmtErr))
	}
	return feed, revTruncated || cmtTruncated, nil
}

func forgejoThreadFeed(
	ctx context.Context, s *session, repo, pr, head string,
) ([]threadscore.Thread, bool, error) {
	auth, api, ref := forgejoAuthFor(s.env, repo, pr)
	if ref != nil {
		return nil, true, ref
	}
	revs, _, revErr := forgejoReviewListRead(ctx, s, auth, api)
	inline, complete := forgejoInline(ctx, s, api, auth, revs)
	feed := threadscore.FromForgejo(decodeThreadPayload(revs), decodeThreadPayload(inline), head)
	return feed, revErr != nil || !complete, revErr
}

func bitbucketThreadFeed(ctx context.Context, s *session, repo, pr string) ([]threadscore.Thread, bool, error) {
	auth, base, ref := bitbucket.Resolve(s.env, repo, pr)
	if ref != nil {
		return nil, true, refusalErr(ref)
	}
	comments, truncated, err := bitbucketWalk(ctx, s, auth, bitbucket.CommentsURL(base))
	if err != nil {
		return nil, true, err
	}
	if truncated {
		return nil, true, internalErrorf("bitbucket comment pages ended early (page cap or repeated next cursor)")
	}
	return threadscore.FromBitbucket(comments), false, nil
}

func azureThreadFeed(ctx context.Context, s *session, repo, pr string) ([]threadscore.Thread, bool, error) {
	target, err := azureTarget(s.env, repo, pr)
	if err != nil {
		return nil, true, err
	}
	raw, truncated, err := azureThreadsRead(ctx, s, target)
	if err != nil {
		return nil, true, err
	}
	return threadscore.FromAzure(decodeThreadPayload(raw)), truncated, nil
}

func azureThreadsRead(ctx context.Context, s *session, target azure.Target) (string, bool, error) {
	args := []string{
		"rest", "--method", "get", flagResource, azureResource,
		"--url", target.Base() + "/threads?api-version=7.1", flagOut, keyJSON,
	}
	res, err := s.cliFetch(ctx, binAz, args...)
	if err != nil {
		return emptyJSONArray, true, err
	}
	if res.StdoutTruncated {
		return emptyJSONArray, true, internalErrorf("azure thread list is larger than the capture limit")
	}
	list, aerr := azureThreadList(res.Stdout)
	if aerr != nil {
		return emptyJSONArray, true, internalErrorf("azure thread list unreadable: %v", aerr)
	}
	return list, false, nil
}

func azureThreadList(stdout string) (string, error) {
	var doc struct {
		Count *int            `json:"count"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		return "", internalErrorf("the thread document is not JSON: %v", err)
	}
	rows, err := jsonArray(string(doc.Value))
	if err != nil {
		return "", err
	}
	if !allObjects(rows) {
		return "", internalErrorf("a row is not an object")
	}
	if doc.Count != nil && *doc.Count != len(rows) {
		return "", internalErrorf("the host counts %d threads and sent %d", *doc.Count, len(rows))
	}
	return string(doc.Value), nil
}

func allObjects(rows []any) bool {
	return !slices.ContainsFunc(rows, func(row any) bool {
		_, ok := row.(map[string]any)
		return !ok
	})
}

func (st *threadsRun) session() (*session, *core.RefusalError) {
	s, ref := threadSession(st.req.ReadRequest, st.progress(), &st.warnings)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	return s, nil
}

func (st *threadsRun) progress() core.Progress {
	if st.req.Runtime != nil {
		return st.req.Progress
	}
	return nil
}

func (st *threadsRun) human(line string) {
	if st.req.Runtime != nil {
		st.req.Human(line)
	}
}

func (st *threadsRun) warn(msg string) {
	st.warnings = append(st.warnings, msg)
	if st.req.Runtime != nil {
		st.req.Warn(msg)
	}
}

func (st *threadsRun) withWarnings(ref *core.RefusalError) *core.RefusalError {
	ref.Warnings = st.warnings
	return ref
}

func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

func asRefusal(err error) (*core.RefusalError, bool) {
	return errors.AsType[*core.RefusalError](err)
}

func (st *threadsRun) selectProvider(ctx context.Context, dir string) (string, *core.RefusalError) {
	selected := st.req.Provider
	if selected == "" {
		selected = bundleProvider(dir)
		if ref := st.checkOriginProvider(ctx, selected); ref != nil {
			return "", ref
		}
	}
	if selected == "" || threadsProvider(selected) == "" {
		return "", st.withWarnings(&core.RefusalError{Code: codeBadProvider, Message: core.Msgf(
			"unknown --provider '%s' (want github|gitlab|gitcafe|forgejo|bitbucket|azure)", selected)})
	}
	return selected, nil
}

func bundleProvider(dir string) string {
	if provider, present := readcommon.OpenBundle(dir).ProviderMarker(); present {
		return provider
	}
	return providerGitHub
}

func (st *threadsRun) checkOriginProvider(ctx context.Context, provider string) *core.RefusalError {
	inferred, source, ref := core.ResolveProvider(ctx, st.req.Commander, st.req.RepoRootPath(), "", st.req.Env)
	if ref != nil {
		if ref.Code == "provider-unknown" {
			return nil
		}
		return st.withWarnings(ref)
	}
	if source == "remote" && inferred != provider {
		remedy := core.Msgf("pass --provider %s to select the bundle explicitly", provider)
		if st.req.Resolve {
			remedy = core.Msgf("run threads resolve in a checkout whose origin is on %s", provider)
		}
		return st.withWarnings(&core.RefusalError{Code: codeBadProvider, Message: core.Msgf(
			"origin provider %q disagrees with bundle provider %q — %s", inferred, provider, core.Trusted(remedy))})
	}
	return nil
}
