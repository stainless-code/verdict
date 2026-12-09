package postcore

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/azure"
	"github.com/stainless-code/verdict/internal/bitbucket"
	"github.com/stainless-code/verdict/internal/core"
	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/curlauth"
	"github.com/stainless-code/verdict/internal/forgejo"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// HostThreads reads every thread on one pull request through the host's own
// CLI or API. ready, pr-wait, the approval recheck, calibrate, and report
// --live all read through it. A failed, capped, or truncated read is an error,
// never a short list. stderr is the host's own diagnosis.
func HostThreads(
	ctx context.Context, cmdr Commander, env map[string]string, provider, repo, pr string,
) (threads []threadscore.Live, stderr string, err error) {
	if !core.CapabilitiesFor(provider).Post {
		err = jq.NewErrf("no live thread read for %s", provider)
		return nil, err.Error(), err
	}
	if cmdr == nil {
		return nil, errNoCommander.Error(), errNoCommander
	}
	_, reader, _ := hostFor(provider)
	return reader.threads(ctx, cmdr, env, repo, pr)
}

// MarkOwn stamps the roots the signed-in account wrote, on a host whose thread
// read does not say so itself.
func MarkOwn(
	ctx context.Context, cmdr Commander, env map[string]string, provider string, threads []threadscore.Live,
) error {
	if provider == providerGitHub {
		return nil
	}
	self, err := SelfLogin(ctx, cmdr, provider, env)
	if err != nil {
		return err
	}
	if !self.Is(self.Login, self.ID) {
		return shapeError("the signed-in account is unreadable")
	}
	for i := range threads {
		threads[i].Own = self.Is(threads[i].Login, threads[i].AuthorID)
	}
	return nil
}

// recheckThreads counts the open threads the approval guard compares, staging
// the host's diagnosis beside the bundle.
func recheckThreads(
	ctx context.Context, cmdr Commander, env map[string]string, provider, repo, pr, dir string,
) (int, string, error) {
	threads, stderr, err := HostThreads(ctx, cmdr, env, provider, repo, pr)
	if werr := atomic.WriteErrSidecar(dir+recheckErrSuffix, []byte(stderr)); werr != nil {
		return 0, "", jq.Sealed("write .recheck.err", werr)
	}
	if err != nil {
		return 0, firstReason(stderr), err
	}
	open, _ := threadscore.OpenCount(threads)
	return open, "", nil
}

// threadPageLimit bounds one GitHub thread walk.
const threadPageLimit = 100

var (
	errThreadPages     = shapeError("review thread pages repeated, or ran past the limit")
	errThreadsTooLarge = shapeError("the thread list is larger than the capture limit")
)

// readThreadsDoc runs one gh or glab thread read. A capture cut at its cap is
// refused outright rather than left to whether the remainder still parses.
func readThreadsDoc(ctx context.Context, cmdr Commander, argv []string) (core.Result, error) {
	res, err := runReadRetry(ctx, cmdr, &core.Command{Argv: argv})
	if err == nil && res.StdoutTruncated {
		res.Stderr = errThreadsTooLarge.Error()
		return res, errThreadsTooLarge
	}
	return res, err
}

type githubPage struct {
	next   string
	stderr string
	nodes  []any
	more   bool
}

func readGitHubPage(ctx context.Context, cmdr Commander, repo, pr, cursor string) (githubPage, error) {
	owner, name := splitOwner(repo)
	argv := append([]string{toolGH}, readcommon.ReviewThreadsArgv(owner, name, pr, cursor)...)
	res, err := readThreadsDoc(ctx, cmdr, argv)
	page := githubPage{stderr: res.Stderr}
	if err != nil {
		return page, err
	}
	page.nodes, page.next, page.more, err = readcommon.ThreadsPage(res.Stdout)
	if err != nil {
		return page, jq.Sealed("github thread page", err)
	}
	return page, nil
}

func (githubHost) threads(
	ctx context.Context, cmdr Commander, _ map[string]string, repo, pr string,
) ([]threadscore.Live, string, error) {
	nodes := []any{}
	seen := map[string]bool{"": true}
	cursor := ""
	for range threadPageLimit {
		page, err := readGitHubPage(ctx, cmdr, repo, pr, cursor)
		if err != nil {
			return nil, page.stderr, err
		}
		nodes = append(nodes, page.nodes...)
		if !page.more {
			return threadscore.LiveGitHub(nodes), page.stderr, nil
		}
		if seen[page.next] {
			break
		}
		seen[page.next], cursor = true, page.next
	}
	return nil, errThreadPages.Error(), errThreadPages
}

func (gitlabHost) threads(
	ctx context.Context, cmdr Commander, _ map[string]string, repo, pr string,
) ([]threadscore.Live, string, error) {
	argv := append(gitlabReadArgv(repo, pr, gitlabDiscussionsPath+gitlabPageQuery), flagPaginate)
	res, err := readThreadsDoc(ctx, cmdr, argv)
	if err != nil {
		return nil, res.Stderr, err
	}
	docs, err := jq.DecodeSlurp(strings.NewReader(res.Stdout))
	if err != nil {
		return nil, res.Stderr, jq.Sealed("slurp gitlab discussions", err)
	}
	// An empty list still arrives as an array, so no document is no answer.
	if len(docs) == 0 {
		return nil, res.Stderr, errRecheckShape
	}
	var discussions []any
	for _, doc := range docs {
		page, ok := doc.([]any)
		if !ok {
			return nil, res.Stderr, errRecheckShape
		}
		discussions = append(discussions, page...)
	}
	return threadscore.LiveGitLab(discussions), res.Stderr, nil
}

// threads reads each submitted review's comments: a pending review's are a
// draft nobody has seen.
func (forgejoHost) threads(
	ctx context.Context, cmdr Commander, env map[string]string, repo, pr string,
) ([]threadscore.Live, string, error) {
	auth, base, ref := forgejo.Resolve(env, repo, pr)
	if ref != nil {
		return nil, ref.Message, forgejoRefusal(ref)
	}
	return forgejoLiveThreads(ctx, cmdr, auth, base)
}

// forgejoLiveThreads reads every submitted review's conversations. A review
// list or a comment list that cannot be read to its end is an error, never a
// shorter list of threads.
func forgejoLiveThreads(
	ctx context.Context, cmdr Commander, auth curlauth.Credential, base string,
) ([]threadscore.Live, string, error) {
	comments, stderr, err := forgejoSubmittedComments(ctx, cmdr, auth, base)
	if err != nil {
		return nil, stderr, err
	}
	return threadscore.LiveForgejo(comments), stderr, nil
}

// forgejoSubmittedComments reads the comments of every submitted review, in
// review order. The unsubmitted drafts are skipped: nobody else sees them.
func forgejoSubmittedComments(
	ctx context.Context, cmdr Commander, auth curlauth.Credential, base string,
) ([]map[string]any, string, error) {
	reviews, err := forgejoReviews(ctx, cmdr, auth, base)
	if err != nil {
		return nil, "", err
	}
	var out []map[string]any
	var notes []string
	for _, review := range reviews {
		if review.State == forgejo.StatePending {
			continue
		}
		comments, stderr, err := forgejoCommentList(ctx, cmdr, auth, forgejo.CommentsURL(base, strconv.Itoa(review.ID)))
		if err != nil {
			return nil, stderr, err
		}
		notes = append(notes, stderr)
		out = append(out, comments...)
	}
	return out, joinNotes(notes), nil
}

// joinNotes keeps the host's own words from every read that said something.
func joinNotes(notes []string) string {
	return strings.Join(slices.DeleteFunc(notes, func(note string) bool { return note == "" }), "\n")
}

func forgejoCommentList(
	ctx context.Context, cmdr Commander, auth curlauth.Credential, url string,
) ([]map[string]any, string, error) {
	raw, stderr, err := forgejoRead(ctx, cmdr, auth, url)
	if err != nil {
		return nil, stderr, err
	}
	comments, ok := forgejo.DecodeComments(raw)
	if !ok {
		return nil, stderr, shapeError("forgejo review comments unreadable")
	}
	return comments, stderr, nil
}

func (bitbucketHost) threads(
	ctx context.Context, cmdr Commander, env map[string]string, repo, pr string,
) ([]threadscore.Live, string, error) {
	auth, base, ref := bitbucket.Resolve(env, repo, pr)
	if ref != nil {
		return nil, ref.Message, bitbucketRefusalOf(ref)
	}
	items, err := bitbucketCommentList(ctx, cmdr, auth, base)
	if err != nil {
		return nil, err.Error(), err
	}
	return threadscore.LiveBitbucket(items), "", nil
}

func (azureHost) threads(
	ctx context.Context, cmdr Commander, env map[string]string, repo, pr string,
) ([]threadscore.Live, string, error) {
	target, ref := azure.Resolve(env, repo, pr)
	if ref != nil {
		return nil, ref.Message, azureRefusalOf(ref)
	}
	items, err := azureThreadList(ctx, cmdr, target)
	if err != nil {
		return nil, err.Error(), err
	}
	return threadscore.LiveAzure(items), "", nil
}
