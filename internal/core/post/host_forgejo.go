package postcore

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/curlauth"
	"github.com/stainless-code/verdict/internal/forgejo"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/untrusted"
)

// Forgejo has no CLI: every read and write is one API call through `curl`.
const (
	toolCurl       = "curl"
	curlFail       = "-sf"
	curlShowStatus = "-sS"
	curlInclude    = "-i"
	curlRequest    = "-X"
	curlDataBinary = "--data-binary"
	curlStdin      = "@-"
	curlJSONHeader = "Content-Type: application/json"

	forgejoSideLeft = "LEFT"

	statusMin = 100
	statusMax = 599
)

const (
	msgForgejoPayload      = "forgejo post payload unreadable"
	msgForgejoLost         = "forgejo did not answer — the review may exist; check the PR before re-running"
	msgForgejoPartial      = "forgejo may have kept %d inline comment(s) on an unsubmitted review — a re-run appends them again"
	msgForgejoDropped      = "forgejo anchors need a numeric line — %d finding(s) withheld from the review"
	msgForgejoDeleted      = "forgejo cannot anchor a comment on a file the change deletes — %d finding(s) withheld at submit"
	msgForgejoMultiLine    = "forgejo anchors are single-line — %d multi-line anchor(s) anchored at their end line"
	msgForgejoDraftUnknown = "post failed: forgejo could not name the token user, so an unsubmitted review draft " +
		"could not be ruled out — nothing was written; re-run when the read works"
	msgForgejoConfig = "post failed: forgejo could not stage the curl credential file — nothing was written"

	msgForgejoNoCommit = "post failed: the payload carries no commit_id — forgejo would pin the review " +
		"to the current head instead of the reviewed one; re-fetch to record the head"
	msgForgejoEvent = "post failed: forgejo has no review event named %q — " +
		"post a comment, an approval, or a request for changes"
	msgForgejoState = "post failed: forgejo answered state %s, not the requested %s — " +
		"a draft review is not feedback; submit or discard it, then post again"
	msgForgejoDraft = "post failed: an unsubmitted review draft exists on this PR — verdict's comments " +
		"would join it and publish it under this review's body; submit or discard the draft, then post again"
	msgForgejoDraftUnread = "post failed: the forgejo review list could not be read to its end, so an " +
		"unsubmitted draft could not be ruled out — nothing was written"
)

type forgejoHost struct{}

func (forgejoHost) tool() string { return toolCurl }

func (forgejoHost) auth(env map[string]string) *core.RefusalError {
	return forgejo.Auth(env)
}

func forgejoRefusal(ref *core.RefusalError) *core.RefusalError {
	return &core.RefusalError{Code: ref.Code, Message: core.Msgf("%s", core.Trusted(ref.Message))}
}

type forgejoPostPayload struct {
	body     string
	event    string
	rawEvent string
	commitID string
	comments []forgejoComment
	warnings []string
}

type forgejoComment struct {
	path  string
	body  string
	left  bool
	line  int
	start int
}

type forgejoHTTP struct {
	body   string
	status int
}

func (forgejoHost) post(ctx context.Context, cmdr Commander, env map[string]string,
	_ core.HostCapabilities, repo, pr, dir, payload string,
) postAttempt {
	auth, url, ref := forgejo.Resolve(env, repo, pr)
	if ref != nil {
		return postRefusal(dir, ref.Message, nil)
	}
	part, ok := parseForgejoPayload(dir, payload)
	if !ok {
		return postFailure(dir, msgForgejoPayload, false, nil)
	}
	warnings := part.warnings
	if part.commitID == "" {
		return postRefusal(dir, msgForgejoNoCommit, warnings)
	}
	if part.event == "" {
		return postRefusal(dir, fmt.Sprintf(msgForgejoEvent, part.rawEvent), warnings)
	}
	if attempt, ok := forgejoDraftGate(ctx, cmdr, auth, url, dir, &warnings); !ok {
		return attempt
	}
	return forgejoSubmit(ctx, cmdr, auth, url, &part, dir, warnings)
}

func forgejoSubmit(ctx context.Context, cmdr Commander, auth curlauth.Credential, url string,
	part *forgejoPostPayload, dir string, warnings []string,
) postAttempt {
	argv, cleanup, cerr := forgejoWriteArgv(auth, url+forgejo.ReviewsPath)
	if cerr != nil {
		return postRefusal(dir, msgForgejoConfig, warnings)
	}
	defer cleanup()
	res, err := forgejoCall(ctx, cmdr, argv, part.requestBody())
	if err != nil {
		return postFailure(dir, msgForgejoLost, true, append(warnings, forgejoLandedWarning(len(part.comments))...))
	}
	answer, ok := parseForgejoResponse(res.Stdout)
	if !ok {
		return postFailure(dir, msgForgejoLost, true, append(warnings, forgejoLandedWarning(len(part.comments))...))
	}
	if answer.status != http.StatusOK {
		return postFailure(dir, forgejoFailureReason(res, answer), true,
			append(warnings, forgejoLandedWarning(len(part.comments))...))
	}
	review, ok := forgejo.DecodeReview(answer.body)
	if !ok {
		return postFailure(dir, msgForgejoPayload, true, append(warnings, forgejoLandedWarning(len(part.comments))...))
	}
	if review.State != part.event {
		return postRefusal(dir, fmt.Sprintf(msgForgejoState, untrusted.Line(review.State), part.event),
			append(warnings, forgejoLandedWarning(len(part.comments))...))
	}
	return postAccepted(dir, forgejoReceiptObject(&review), res.Stderr, warnings)
}

// forgejoDraftGate refuses a PR whose token user already holds an unsubmitted
// review: Forgejo attaches each new comment to that draft and submits the whole
// thing.
func forgejoDraftGate(ctx context.Context, cmdr Commander, auth curlauth.Credential, url, dir string,
	warnings *[]string,
) (postAttempt, bool) {
	me, err := forgejoSelfLogin(ctx, cmdr, auth, forgejo.UserURL(url))
	if err != nil {
		return postRefusal(dir, msgForgejoDraftUnknown, *warnings), false
	}
	reviews, err := forgejoReviews(ctx, cmdr, auth, url)
	if err != nil {
		return postRefusal(dir, core.Msgf("%s: %v", msgForgejoDraftUnread, err), *warnings), false
	}
	for _, review := range reviews {
		if review.State == forgejo.StatePending && review.User.Login == me {
			return postRefusal(dir, msgForgejoDraft, *warnings), false
		}
	}
	return postAttempt{}, true
}

// forgejoLandedWarning names what a failed write may already have created:
// Forgejo creates one comment per entry before submitting.
func forgejoLandedWarning(n int) []string {
	if n == 0 {
		return nil
	}
	return []string{fmt.Sprintf(msgForgejoPartial, n)}
}

func forgejoFailureReason(res core.Result, answer forgejoHTTP) string {
	if message := forgejoMessage(answer.body); message != "" {
		return message
	}
	if res.Stderr != "" {
		return res.Stderr
	}
	return "HTTP " + strconv.Itoa(answer.status)
}

func forgejoMessage(body string) string {
	doc, err := jq.Decode([]byte(body))
	if err != nil {
		return ""
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return ""
	}
	return jq.StrOf(m["message"])
}

// parseForgejoResponse reads the status code out of the last status line of one
// `curl -i` document: a proxy's tunnel answer comes first.
func parseForgejoResponse(raw string) (forgejoHTTP, bool) {
	head, body := curlauth.FinalResponse(strings.ReplaceAll(raw, "\r\n", "\n"))
	fields := strings.Fields(strings.SplitN(head, "\n", 2)[0])
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/") {
		return forgejoHTTP{}, false
	}
	status, err := strconv.Atoi(fields[1])
	if err != nil || status < statusMin || status > statusMax {
		return forgejoHTTP{}, false
	}
	return forgejoHTTP{status: status, body: body}, true
}

// forgejoWriteArgv is the one write a Forgejo post makes. `-i` carries the
// status line and the host's own error body where `-f` would throw both away
// on 4xx.
func forgejoWriteArgv(auth curlauth.Credential, url string) (argv []string, cleanup func(), err error) {
	return forgejoMethodArgv(auth, methodPost, url)
}

func forgejoMethodArgv(auth curlauth.Credential, method, url string) (argv []string, cleanup func(), err error) {
	argv, cleanup, err = auth.FileArgv(curlShowStatus, curlInclude, "-H", curlJSONHeader,
		curlRequest, method, curlDataBinary, curlStdin, url)
	if err != nil {
		return nil, nil, jq.Sealed("forgejo credential file", err)
	}
	return append([]string{toolCurl}, argv...), cleanup, nil
}

func forgejoReadArgv(auth curlauth.Credential, args ...string) (argv []string, stdin string) {
	argv, stdin = auth.StdinArgv(append([]string{curlFail}, args...)...)
	return append([]string{toolCurl}, argv...), stdin
}

func forgejoCall(ctx context.Context, cmdr Commander, argv []string, body string) (core.Result, error) {
	cmd := &core.Command{Argv: argv}
	if body != "" {
		cmd.Stdin = strings.NewReader(body)
	}
	res, err := cmdr.Run(ctx, cmd)
	if err != nil {
		return res, jq.Sealed("forgejo call", err)
	}
	return res, nil
}

func forgejoRead(ctx context.Context, cmdr Commander, auth curlauth.Credential, args ...string) (body, stderr string, err error) {
	if cmdr == nil {
		return "", errNoCommander.Error(), errNoCommander
	}
	argv, stdin := forgejoReadArgv(auth, args...)
	res, err := runReadRetry(ctx, cmdr, &core.Command{Argv: argv, Stdin: strings.NewReader(stdin)})
	if err != nil {
		return "", res.Stderr, err
	}
	if res.StdoutTruncated {
		return "", errThreadsTooLarge.Error(), errThreadsTooLarge
	}
	return res.Stdout, res.Stderr, nil
}

func forgejoSelfLogin(ctx context.Context, cmdr Commander, auth curlauth.Credential, userURL string) (string, error) {
	raw, _, err := forgejoRead(ctx, cmdr, auth, userURL)
	if err != nil {
		return "", err
	}
	user, ok := forgejo.DecodeUser(raw)
	if !ok || user.Login == "" {
		return "", shapeError("forgejo user read unreadable")
	}
	return user.Login, nil
}

func forgejoReviews(ctx context.Context, cmdr Commander, auth curlauth.Credential, base string) ([]forgejo.Review, error) {
	pages, err := forgejoReviewPages(ctx, cmdr, auth, base)
	if err != nil {
		return nil, err
	}
	var out []forgejo.Review
	for _, page := range pages {
		reviews, ok := forgejo.DecodeReviews(page)
		if !ok {
			return nil, shapeError("forgejo review list unreadable")
		}
		out = append(out, reviews...)
	}
	return out, nil
}

// forgejoReviewPages walks the review list; only the headers say where it
// ends.
func forgejoReviewPages(ctx context.Context, cmdr Commander, auth curlauth.Credential, base string) ([]string, error) {
	pages, _, err := forgejo.WalkReviews(func(page int) (string, error) {
		raw, _, err := forgejoRead(ctx, cmdr, auth, curlInclude, forgejo.ReviewPageURL(base, page))
		return raw, err
	})
	if err != nil {
		return nil, jq.Sealed("forgejo review list", err)
	}
	return pages, nil
}

func (part *forgejoPostPayload) requestBody() string {
	comments := make([]any, 0, len(part.comments))
	for _, c := range part.comments {
		obj := jq.NewObj(fieldPath, c.path, fieldBody, c.body)
		if c.left {
			obj.Set("old_position", c.line)
		} else {
			obj.Set("new_position", c.line)
		}
		comments = append(comments, obj)
	}
	return jq.NewObj(
		fieldBody, part.body,
		"event", part.event,
		"commit_id", part.commitID,
		fieldComments, comments,
	).MarshalPretty()
}

func parseForgejoPayload(dir, payload string) (forgejoPostPayload, bool) {
	doc, err := jq.DecodeOrdered([]byte(payload))
	if err != nil {
		return forgejoPostPayload{}, false
	}
	obj, ok := doc.(*jq.Obj)
	if !ok || obj == nil {
		return forgejoPostPayload{}, false
	}
	rawEvent := orderedString(obj, "event")
	part := forgejoPostPayload{
		body:     orderedString(obj, fieldBody),
		event:    forgejoEvent(rawEvent),
		rawEvent: rawEvent,
		commitID: orderedString(obj, "commit_id"),
	}
	comments, _ := obj.Get(fieldComments)
	kept, losses := forgejoKeptComments(jq.Elements(comments), forgejoNewSidePaths(dir))
	part.comments = kept
	part.warnings = forgejoAnchorWarnings(losses)
	return part, true
}

type forgejoLosses struct {
	dropped int
	deleted int
	multi   int
}

type forgejoClass int

const (
	forgejoKeep forgejoClass = iota
	forgejoDrop
	forgejoDelete
)

func forgejoKeptComments(raw []any, newSide map[string]bool) ([]forgejoComment, forgejoLosses) {
	kept := make([]forgejoComment, 0, len(raw))
	var losses forgejoLosses
	for _, el := range raw {
		comment, class := classifyForgejoComment(el, newSide)
		switch class {
		case forgejoDrop:
			losses.dropped++
		case forgejoDelete:
			losses.deleted++
		default:
			if comment.start > 0 && comment.start != comment.line {
				losses.multi++
			}
			kept = append(kept, comment)
		}
	}
	return kept, losses
}

func classifyForgejoComment(raw any, newSide map[string]bool) (forgejoComment, forgejoClass) {
	comment, ok := forgejoCommentOf(raw)
	switch {
	case !ok:
		return forgejoComment{}, forgejoDrop
	case comment.left && !newSide[comment.path]:
		return forgejoComment{}, forgejoDelete
	default:
		return comment, forgejoKeep
	}
}

func forgejoCommentOf(raw any) (forgejoComment, bool) {
	m, ok := raw.(*jq.Obj)
	if !ok || m == nil {
		return forgejoComment{}, false
	}
	comment := forgejoComment{
		path:  forgejoPath(orderedString(m, fieldPath)),
		body:  orderedString(m, fieldBody),
		left:  strings.EqualFold(orderedString(m, "side"), forgejoSideLeft),
		line:  orderedInt(m, fieldLine),
		start: orderedInt(m, fieldStartLine),
	}
	if comment.path == "" || comment.body == "" || comment.line <= 0 {
		return forgejoComment{}, false
	}
	return comment, true
}

func forgejoPath(path string) string {
	for _, prefix := range []string{"a/", "b/"} {
		if rest, ok := strings.CutPrefix(path, prefix); ok {
			return rest
		}
	}
	return path
}

func forgejoNewSidePaths(dir string) map[string]bool {
	hs, err := hunks.Load(dir)
	if err != nil {
		return nil
	}
	paths := make(map[string]bool, len(hs))
	for _, h := range hs {
		if h.Side == hunkSideNew {
			paths[h.File] = true
		}
	}
	return paths
}

func forgejoAnchorWarnings(losses forgejoLosses) []string {
	var warnings []string
	for _, loss := range []struct {
		message string
		n       int
	}{
		{message: msgForgejoDropped, n: losses.dropped},
		{message: msgForgejoDeleted, n: losses.deleted},
		{message: msgForgejoMultiLine, n: losses.multi},
	} {
		if loss.n > 0 {
			warnings = append(warnings, fmt.Sprintf(loss.message, loss.n))
		}
	}
	return warnings
}

// forgejoEvent maps verdict's payload event onto Forgejo's: sending APPROVE
// creates a PENDING draft with a 200, so the approval goes out as APPROVED.
func forgejoEvent(event string) string {
	switch event {
	case eventApprove:
		return forgejo.EventApproved
	case eventRequestChanges:
		return forgejo.EventRequestChanges
	case eventComment:
		return forgejo.EventComment
	default:
		return ""
	}
}

func forgejoReceiptObject(review *forgejo.Review) string {
	obj := jq.NewObj(
		"id", review.ID,
		"state", review.State,
		"html_url", review.HTMLURL,
		"submitted_at", review.SubmittedAt,
	)
	return strings.TrimRight(jq.PrettyOrdered(obj), newline)
}

func (forgejoHost) liveSHA(ctx context.Context, cmdr Commander, env map[string]string, repo, pr string) (string, error) {
	auth, base, ref := forgejo.Resolve(env, repo, pr)
	if ref != nil {
		return "", forgejoRefusal(ref)
	}
	raw, _, err := forgejoRead(ctx, cmdr, auth, base)
	if err != nil {
		return "", err
	}
	return forgejo.DecodePull(raw).Head.SHA, nil
}

func (forgejoHost) selfLogin(ctx context.Context, cmdr Commander, env map[string]string) (threadscore.Identity, error) {
	auth, api, ref := forgejo.APIBase(env)
	if ref != nil {
		return threadscore.Identity{}, forgejoRefusal(ref)
	}
	login, err := forgejoSelfLogin(ctx, cmdr, auth, api+"/user")
	return threadscore.Identity{Login: login}, err
}

func (forgejoHost) listSummaryComments(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr string,
) ([]summaryRemoteComment, error) {
	auth, base, ref := forgejo.Resolve(env, repo, pr)
	if ref != nil {
		return nil, forgejoRefusal(ref)
	}
	// The list takes no page or limit and answers every comment.
	raw, _, err := forgejoRead(ctx, cmdr, auth, forgejo.IssueCommentsURL(base))
	if err != nil {
		return nil, err
	}
	items, err := publicationList(raw)
	if err != nil {
		return nil, err
	}
	return summaryCommentsFromMaps(items), nil
}

func (forgejoHost) createSummaryComment(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr, body string,
) (summaryRemoteComment, error) {
	auth, base, ref := forgejo.Resolve(env, repo, pr)
	if ref != nil {
		return summaryRemoteComment{}, forgejoRefusal(ref)
	}
	return forgejoSummaryWrite(ctx, cmdr, auth, methodPost, forgejo.IssueCommentsURL(base), body)
}

func (forgejoHost) updateSummaryComment(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr, commentID, body string,
) (summaryRemoteComment, error) {
	auth, base, ref := forgejo.Resolve(env, repo, pr)
	if ref != nil {
		return summaryRemoteComment{}, forgejoRefusal(ref)
	}
	url, ok := forgejo.CommentURL(base, commentID)
	if !ok {
		return summaryRemoteComment{}, forgejoRefusal(&core.RefusalError{
			Code: forgejo.CodeBadTarget, Message: core.Msgf("forgejo needs a numeric comment id, got %q", commentID),
		})
	}
	return forgejoSummaryWrite(ctx, cmdr, auth, methodPatch, url, body)
}

func forgejoSummaryWrite(ctx context.Context, cmdr Commander, auth curlauth.Credential,
	method, url, body string,
) (summaryRemoteComment, error) {
	if strings.TrimSpace(body) == "" {
		return summaryRemoteComment{}, shapeError(errEmptySummary)
	}
	if cmdr == nil {
		return summaryRemoteComment{}, errNoCommander
	}
	argv, cleanup, err := forgejoMethodArgv(auth, method, url)
	if err != nil {
		return summaryRemoteComment{}, err
	}
	defer cleanup()
	res, callErr := forgejoCall(ctx, cmdr, argv, jq.NewObj(fieldBody, body).MarshalPretty())
	if callErr != nil {
		return summaryRemoteComment{}, callErr
	}
	answer, ok := parseForgejoResponse(res.Stdout)
	if !ok {
		return summaryRemoteComment{}, shapeError(msgForgejoLost)
	}
	if answer.status != http.StatusOK && answer.status != http.StatusCreated {
		return summaryRemoteComment{}, shapeError(forgejoFailureReason(res, answer))
	}
	return decodeSummaryCommentObject(answer.body)
}

func (forgejoHost) postedInlineURLs(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr string, review *jq.Obj,
) ([]summaryInlineLink, error) {
	id := summaryReviewID(review)
	if id == "" || cmdr == nil {
		return nil, nil
	}
	auth, base, ref := forgejo.Resolve(env, repo, pr)
	if ref != nil {
		return nil, forgejoRefusal(ref)
	}
	raw, _, err := forgejoRead(ctx, cmdr, auth, forgejo.CommentsURL(base, id))
	if err != nil {
		return nil, err
	}
	items, err := publicationList(raw)
	if err != nil {
		return nil, err
	}
	return inlineLinksFromMaps(items), nil
}
