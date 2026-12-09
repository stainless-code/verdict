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

// ThreadsRequest carries one threads refresh invocation: the shared read
// runtime plus the provider override. The verb re-reads only the provider's
// thread surface, so it never touches the diff or the rest of the bundle.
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

// ThreadsResponse carries the refresh outcome: envelope identity, the typed
// data profile, and accumulated warnings. Human lines stream through the
// runtime progress observer.
type ThreadsResponse struct {
	Data     *ThreadsData
	Resolve  *ThreadsResolveData
	Repo     string
	Pr       string
	At       string
	Next     string
	Warnings []string
}

// ThreadsData is the threads verb's --json data profile: what was refreshed
// and a machine-readable tally over the feed.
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

// openBundle resolves the request's bundle under the shared name guard and
// proves the fetch that created it left a PR record beside it.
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

// RunThreads executes `threads <owner/repo> <pr> [--provider <name>]`:
// re-read the provider's review conversations and rewrite only
// .verdict/state/<pr>/threads.json. Human progress streams through the runtime
// observer; the adapter renders the envelope.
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

// read re-reads the provider feed. An empty failed read refuses instead of
// erasing a good prior feed; a partial read warns and keeps what it got.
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

// write rewrites the feed and builds the data profile.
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

// threadsProvider validates the provider override, defaulting to github.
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

// readThreadsSource re-reads one provider's thread surface and normalizes it.
// truncated reports an incomplete read (a later page failed or a host cap was
// hit); err reports a total failure the caller must not paper over with an
// empty feed.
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

// cafeThreadFeed re-reads GitCafe's reviews and comments pages. A read that
// yields no thread at all refuses with both causes; a partial read keeps what
// arrived and reports itself truncated, so the feed never looks complete.
func cafeThreadFeed(ctx context.Context, s *session, repo, pr string) ([]threadscore.Thread, bool, error) {
	revs, revTruncated, revErr := fetchCafePages(cafeReviewsPage(ctx, s, repo, pr))
	cmts, cmtTruncated, cmtErr := fetchCafePages(cafeCommentsPage(ctx, s, repo, pr))
	feed := threadscore.FromGitCafe(decodeThreadPayload(revs), decodeThreadPayload(cmts))
	if len(feed) == 0 && (revErr != nil || cmtErr != nil) {
		return nil, true, internalErrorf("gitcafe thread read failed: %v", errors.Join(revErr, cmtErr))
	}
	return feed, revTruncated || cmtTruncated, nil
}

// forgejoThreadFeed re-reads Forgejo reviews and their inline comments.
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

// bitbucketThreadFeed re-reads the comment pages. A page that cannot be read,
// or a walk the page cap or a repeated cursor cut short, fails the refresh, so
// the previous feed stays; only a complete feed replaces it.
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

// azureThreadFeed re-reads the Azure thread list.
func azureThreadFeed(ctx context.Context, s *session, repo, pr string) ([]threadscore.Thread, bool, error) {
	// A refresh reads the thread list alone, so it needs neither the PR clone
	// nor a git credential.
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

// azureThreadsRead reads the thread document and returns its list as one JSON
// array. The whole `{count, value}` document is read, not just the list, so a
// `count` that disagrees with the rows is seen. A read that exited zero but
// did not answer with a whole list (a null body, a bare array, a cut capture,
// or text) is an error, never a pull request with no threads.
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

// azureThreadList reads the list out of the thread document: a list of
// objects whose length is the document's own `count`, when it gives one.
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

// allObjects reports a list whose every element is a JSON object. A scalar
// among the threads would be dropped by the feed, leaving a short list that
// still reads as complete.
func allObjects(rows []any) bool {
	return !slices.ContainsFunc(rows, func(row any) bool {
		_, ok := row.(map[string]any)
		return !ok
	})
}

// session builds the refresh session: the injected commander, clock, env, and
// warning sink.
func (st *threadsRun) session() (*session, *core.RefusalError) {
	s, ref := threadSession(st.req.ReadRequest, st.progress(), &st.warnings)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	return s, nil
}

// progress returns the injected progress observer (nil when unset).
func (st *threadsRun) progress() core.Progress {
	if st.req.Runtime != nil {
		return st.req.Progress
	}
	return nil
}

// human streams one human output line through the progress observer.
func (st *threadsRun) human(line string) {
	if st.req.Runtime != nil {
		st.req.Human(line)
	}
}

// warn records and streams one warning.
func (st *threadsRun) warn(msg string) {
	st.warnings = append(st.warnings, msg)
	if st.req.Runtime != nil {
		st.req.Warn(msg)
	}
}

// withWarnings attaches the accumulated warnings to a refusal.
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
