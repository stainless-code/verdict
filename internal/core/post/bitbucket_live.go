package postcore

import (
	"context"
	"net/http"
	"strconv"

	"github.com/stainless-code/verdict/internal/bitbucket"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/curlauth"
	"github.com/stainless-code/verdict/internal/jq"
)

// BitbucketPR is one pull request's live read surface for the gates: the same
// transport, paging rule, and head rule post uses.
type BitbucketPR struct {
	cmdr Commander
	auth curlauth.Credential
	base string
}

// OpenBitbucket validates the target before the credential is ever attached.
func OpenBitbucket(cmdr Commander, env map[string]string, repo, pr string) (*BitbucketPR, *core.RefusalError) {
	auth, base, ref := bitbucket.Resolve(env, repo, pr)
	if ref != nil {
		return nil, ref
	}
	return &BitbucketPR{cmdr: cmdr, auth: auth, base: base}, nil
}

// BitbucketPull is one live pull request read.
type BitbucketPull struct {
	// Doc is the decoded pull request.
	Doc map[string]any
	// Head is the head commit in full, or empty when it could not be resolved.
	Head string
	// Abbrev is the head as the host wrote it. It names the head only by
	// string equality with the same text, never by prefix.
	Abbrev string
}

// Pull reads the pull request and names its head in full. err is the pull
// request read alone: a head that cannot be resolved leaves Head empty.
func (b *BitbucketPR) Pull(ctx context.Context) (pull BitbucketPull, stderr string, err error) {
	raw, stderr, err := bitbucketRead(ctx, b.cmdr, b.auth, b.base)
	if err != nil {
		return BitbucketPull{}, stderr, err
	}
	decoded, derr := jq.Decode([]byte(raw))
	doc, ok := jq.AsMap(decoded)
	if derr != nil || !ok {
		return BitbucketPull{}, stderr, shapeError("bitbucket pull request unreadable")
	}
	pull = BitbucketPull{Doc: doc, Abbrev: bitbucket.DecodePull(raw).Source.Commit.Hash}
	if head, herr := bitbucketHeadRead(ctx, b.cmdr, b.auth, b.base, raw); herr == nil {
		pull.Head = head
	}
	return pull, stderr, nil
}

// Commit names one commit in full, as a head is named.
func (b *BitbucketPR) Commit(ctx context.Context, hash string) (string, error) {
	return bitbucketCommitHash(ctx, b.cmdr, b.auth, b.base, hash)
}

// List reads every page of one list under the pull request. A failed, capped,
// or unreadable page is an error, never a short list.
func (b *BitbucketPR) List(ctx context.Context, path string) ([]map[string]any, string, error) {
	return bitbucketList(ctx, b.cmdr, b.auth, b.base, b.base+path)
}

// RepoList is List for a path under the repository.
func (b *BitbucketPR) RepoList(ctx context.Context, path string) ([]map[string]any, string, error) {
	return bitbucketList(ctx, b.cmdr, b.auth, b.base, bitbucket.RepoBase(b.base)+path)
}

// bitbucketList follows the server-supplied next URL while it stays on the API
// origin.
func bitbucketList(
	ctx context.Context, cmdr Commander, auth curlauth.Credential, base, url string,
) ([]map[string]any, string, error) {
	out := []map[string]any{}
	for range bitbucketMaxCommentPages {
		page, next, stderr, err := bitbucketReadPage(ctx, cmdr, auth, base, url)
		if err != nil {
			return nil, stderr, err
		}
		out = append(out, page...)
		if next == "" {
			return out, stderr, nil
		}
		url = next
	}
	return nil, "", shapeError("bitbucket pagination exceeded limit")
}

// bitbucketReadPage reads one page and the next url it names. A page that is
// not a page, or a next url that leaves the API origin, is no answer.
func bitbucketReadPage(
	ctx context.Context, cmdr Commander, auth curlauth.Credential, base, url string,
) (page []map[string]any, next, stderr string, err error) {
	raw, stderr, err := bitbucketFollowRead(ctx, cmdr, auth, url)
	if err != nil {
		return nil, "", stderr, err
	}
	page, next, ok := bitbucket.DecodePage(raw)
	if !ok {
		return nil, "", stderr, shapeError("bitbucket list page unreadable")
	}
	if next != "" && !bitbucket.SameOrigin(base, next) {
		return nil, "", stderr, shapeError("bitbucket next url off origin")
	}
	return page, next, stderr, nil
}

// bitbucketHeadRead names the head of one pull request read in full.
func bitbucketHeadRead(ctx context.Context, cmdr Commander, auth curlauth.Credential, base, pull string) (string, error) {
	return bitbucketCommitHash(ctx, cmdr, auth, base, bitbucket.DecodePull(pull).Source.Commit.Hash)
}

func bitbucketCommitHash(ctx context.Context, cmdr Commander, auth curlauth.Credential, base, hash string) (string, error) {
	full, err := bitbucket.HeadHash(base, hash, func(url string) (string, error) {
		body, _, err := bitbucketRead(ctx, cmdr, auth, url)
		return body, err
	})
	if err != nil {
		return "", jq.Sealed("bitbucket head", err)
	}
	return full, nil
}

// bitbucketThreadWrite posts one write against a comment. Every part of the
// target is checked before the credential is staged.
func bitbucketThreadWrite(
	ctx context.Context, cmdr Commander, env map[string]string, repo, pr, commentID string,
	request func(base string, id int) (url, body string),
) (bitbucketHTTP, core.Result, error) {
	id, ok := bitbucket.ThreadID(commentID)
	if !ok {
		return bitbucketHTTP{}, core.Result{}, &core.RefusalError{Code: bitbucket.CodeBadTarget, Message: core.Msgf(
			"bitbucket needs a numeric comment id, got %q", commentID)}
	}
	auth, base, ref := bitbucket.Resolve(env, repo, pr)
	if ref != nil {
		return bitbucketHTTP{}, core.Result{}, bitbucketRefusalOf(ref)
	}
	url, body := request(base, id)
	argv, cleanup, err := bitbucketMethodArgv(auth, methodPost, url)
	if err != nil {
		return bitbucketHTTP{}, core.Result{}, err
	}
	defer cleanup()
	res, err := bitbucketCall(ctx, cmdr, argv, body)
	if err != nil {
		return bitbucketHTTP{}, res, err
	}
	answer, ok := parseBitbucketResponse(res.Stdout)
	if !ok {
		return bitbucketHTTP{}, res, shapeError("bitbucket did not answer — check the pull request before re-running")
	}
	return answer, res, nil
}

// resolveThread resolves one top-level comment. A conflict is a thread that is
// already resolved, which is what was asked for.
func (bitbucketHost) resolveThread(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr, threadID string,
) error {
	answer, res, err := bitbucketThreadWrite(ctx, cmdr, env, repo, pr, threadID, func(base string, id int) (string, string) {
		return base + bitbucket.CommentsPath + "/" + strconv.Itoa(id) + "/resolve", `{}`
	})
	if err != nil {
		return err
	}
	if bitbucketOK(answer.status) || answer.status == http.StatusConflict {
		return nil
	}
	return bitbucketThreadRefusal("did not resolve comment", threadID, res, answer)
}

func (bitbucketHost) replyThread(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr, rootID, _, body string,
) (string, error) {
	answer, res, err := bitbucketThreadWrite(ctx, cmdr, env, repo, pr, rootID, func(base string, id int) (string, string) {
		doc := jq.NewObj("content", jq.NewObj("raw", body), "parent", jq.NewObj(fieldID, id))
		return base + bitbucket.CommentsPath, doc.MarshalPretty()
	})
	if err != nil {
		return "", err
	}
	if !bitbucketOK(answer.status) {
		return "", bitbucketThreadRefusal("did not reply to comment", rootID, res, answer)
	}
	return replyID(answer.body)
}

// bitbucketThreadRefusal names a refused thread write. Bitbucket answers a
// comment that is not top level with 403, which reads like a missing
// permission, so the sentence names both.
func bitbucketThreadRefusal(what, commentID string, res core.Result, answer bitbucketHTTP) *core.RefusalError {
	reason := bitbucketFailureReason(res, answer)
	if answer.status == http.StatusForbidden {
		reason = "HTTP 403, it is not a top-level comment (was its parent deleted?) or the token may not write here: " + reason
	}
	return &core.RefusalError{Code: codeThreadsFailed, Message: core.Msgf("bitbucket %s %s: %s", what, commentID, reason)}
}
