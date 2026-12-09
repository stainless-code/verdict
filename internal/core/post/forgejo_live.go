package postcore

import (
	"context"
	"net/http"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/curlauth"
	"github.com/stainless-code/verdict/internal/forgejo"
	"github.com/stainless-code/verdict/internal/jq"
)

// ForgejoPR is one pull request's live read surface for the gates: the same
// transport and the same completeness rules post uses.
type ForgejoPR struct {
	cmdr Commander
	auth curlauth.Credential
	base string
}

// OpenForgejo validates the target before the credential is ever attached.
func OpenForgejo(cmdr Commander, env map[string]string, repo, pr string) (*ForgejoPR, *core.RefusalError) {
	auth, base, ref := forgejo.Resolve(env, repo, pr)
	if ref != nil {
		return nil, forgejoRefusal(ref)
	}
	return &ForgejoPR{cmdr: cmdr, auth: auth, base: base}, nil
}

// Pull reads the pull request. A state, draft flag, or head the host did not
// give is an error, never a default. stderr is the host's own words for the
// caller that stages them.
func (f *ForgejoPR) Pull(ctx context.Context) (doc forgejo.PullDoc, stderr string, err error) {
	raw, stderr, err := forgejoRead(ctx, f.cmdr, f.auth, f.base)
	if err != nil {
		return forgejo.PullDoc{}, stderr, err
	}
	doc, ok := forgejo.DecodePullDoc(raw)
	if !ok {
		return forgejo.PullDoc{}, stderr, shapeError("forgejo pull request unreadable")
	}
	return doc, stderr, nil
}

// Statuses reads every commit status of one commit. A failed, shapeless, or
// short read is an error, and a commit with no status at all is an empty list.
func (f *ForgejoPR) Statuses(ctx context.Context, sha string) ([]forgejo.Status, error) {
	if !forgejo.WholeSHA(sha) {
		return nil, shapeError("forgejo head is not a whole commit id")
	}
	rows, err := forgejo.WalkStatuses(func(page int) (string, error) {
		url, _ := forgejo.StatusPageURL(f.base, sha, page)
		raw, _, err := forgejoRead(ctx, f.cmdr, f.auth, curlInclude, url)
		return raw, err
	})
	if err != nil {
		return nil, jq.Sealed("forgejo statuses", err)
	}
	return rows, nil
}

// Reviews reads every review, drafts included, as the draft check does.
func (f *ForgejoPR) Reviews(ctx context.Context) ([]forgejo.Review, error) {
	return forgejoReviews(ctx, f.cmdr, f.auth, f.base)
}

// ReviewComments reads every submitted review's comments as the host gives
// them, for a caller that matches on the raw rows.
func (f *ForgejoPR) ReviewComments(ctx context.Context) ([]map[string]any, error) {
	comments, _, err := forgejoSubmittedComments(ctx, f.cmdr, f.auth, f.base)
	return comments, err
}

// ChangedFiles lists the files the commits between two heads touched. Only
// whole commit ids reach the URL.
func (f *ForgejoPR) ChangedFiles(ctx context.Context, from, to string) ([]string, error) {
	url, ok := forgejo.CompareURL(f.base, from, to)
	if !ok {
		return nil, shapeError("forgejo compare needs whole commit ids")
	}
	raw, _, err := forgejoRead(ctx, f.cmdr, f.auth, url)
	if err != nil {
		return nil, err
	}
	files, ok := forgejo.DecodeCompareFiles(raw)
	if !ok {
		return nil, shapeError("forgejo compare unreadable")
	}
	return files, nil
}

// Reactions reads one comment's reactions. The comment id is checked before it
// reaches the URL.
func (f *ForgejoPR) Reactions(ctx context.Context, commentID string) ([]forgejo.Reaction, error) {
	url, ok := forgejo.ReactionsURL(f.base, commentID)
	if !ok {
		return nil, shapeError("forgejo needs a numeric comment id")
	}
	raw, _, err := forgejoRead(ctx, f.cmdr, f.auth, url)
	if err != nil {
		return nil, err
	}
	reactions, ok := forgejo.DecodeReactions(raw)
	if !ok {
		return nil, shapeError("forgejo reactions unreadable")
	}
	return reactions, nil
}

// replyThread answers one conversation. The root comment is read again first,
// because the write needs the review it belongs to and the line it hangs on,
// and a thread that moved or went away since the feed was written must not be
// answered into the wrong place. Every part of the target is checked before the
// credential is staged.
func (forgejoHost) replyThread(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr, rootID, _, body string,
) (string, error) {
	auth, base, ref := forgejo.Resolve(env, repo, pr)
	if ref != nil {
		return "", forgejoRefusal(ref)
	}
	target, err := forgejoReplyTarget(ctx, cmdr, auth, base, rootID)
	if err != nil {
		return "", err
	}
	url, ok := forgejo.ReviewCommentsURL(base, target.review)
	if !ok {
		return "", forgejoThreadRefusal("could not place a reply to comment", rootID, "its review id is unreadable")
	}
	argv, cleanup, err := forgejoWriteArgv(auth, url)
	if err != nil {
		return "", err
	}
	defer cleanup()
	res, err := forgejoCall(ctx, cmdr, argv, target.payload(body))
	if err != nil {
		return "", err
	}
	answer, ok := parseForgejoResponse(res.Stdout)
	if !ok {
		return "", shapeError("forgejo did not answer — check the pull request before re-running")
	}
	if answer.status != http.StatusOK {
		return "", forgejoThreadRefusal("did not reply to comment", rootID, forgejoFailureReason(res, answer))
	}
	return replyID(answer.body)
}

// forgejoReplyAt is where a reply lands: the review and the line of the root.
type forgejoReplyAt struct {
	review string
	path   string
	line   int
	left   bool
}

func (t *forgejoReplyAt) payload(body string) string {
	obj := jq.NewObj(fieldBody, body, fieldPath, t.path)
	if t.left {
		obj.Set("old_position", t.line)
	} else {
		obj.Set("new_position", t.line)
	}
	return obj.MarshalPretty()
}

// forgejoReplyTarget finds the root comment among the live conversations. A
// root that is not there, or that names no review, file, or line, is a refusal:
// a reply with no anchor would open a new thread instead of answering one.
func forgejoReplyTarget(
	ctx context.Context, cmdr Commander, auth curlauth.Credential, base, rootID string,
) (forgejoReplyAt, error) {
	live, _, err := forgejoLiveThreads(ctx, cmdr, auth, base)
	if err != nil {
		return forgejoReplyAt{}, err
	}
	for i := range live {
		conversation, ok := live[i].Raw.([]map[string]any)
		if !ok || len(conversation) == 0 || jq.Interp(conversation[0]["id"]) != rootID {
			continue
		}
		return forgejoRootTarget(conversation[0], rootID)
	}
	return forgejoReplyAt{}, forgejoThreadRefusal("could not find comment", rootID, "it is not the root of a thread on this pull request")
}

func forgejoRootTarget(root map[string]any, rootID string) (forgejoReplyAt, error) {
	at := forgejoReplyAt{review: jq.Interp(root["pull_request_review_id"]), path: jq.StrOf(root[fieldPath])}
	position, _ := jq.IntOf(root["position"])
	original, _ := jq.IntOf(root["original_position"])
	switch {
	case position > 0:
		at.line = position
	case original > 0:
		at.line, at.left = original, true
	}
	if at.review == "" || at.path == "" || at.line <= 0 {
		return forgejoReplyAt{}, forgejoThreadRefusal("could not place a reply to comment", rootID, "it names no review, file, or line")
	}
	return at, nil
}

// forgejoThreadRefusal names a refused thread write.
func forgejoThreadRefusal(what, commentID, reason string) *core.RefusalError {
	return &core.RefusalError{Code: codeThreadsFailed, Message: core.Msgf("forgejo %s %s: %s", what, commentID, reason)}
}
