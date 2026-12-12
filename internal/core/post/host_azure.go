package postcore

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/azure"
	"github.com/stainless-code/verdict/internal/core"
	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// Azure DevOps has no review CLI, so every call is one `az rest` invocation
// under `az login`. Core `az rest` does not read the PAT
// `AZURE_DEVOPS_EXT_PAT`; the `az devops` extension does. Azure pins a thread
// to the pull request, not to a commit.
const (
	toolAz = "az"

	azRestCmd      = "rest"
	azFlagURL      = "--url"
	azFlagBody     = "--body"
	azFlagHeader   = "--headers"
	azFlagResource = "--resource"

	// azResourceDevOps is the Entra application id a token is bought for:
	// `az rest` cannot derive a resource from a `dev.azure.com` URL and
	// refuses to acquire a token without it.
	azResourceDevOps = "499b84ac-1321-427f-aa17-267ca6975798"

	azMethodGet   = "get"
	azMethodPost  = "post"
	azMethodPatch = "patch"

	azBodyFilePrefix = "@"

	azJSONHeader = "Content-Type=application/json"

	azureBodyFileMode = 0o600

	azureSideLeft = "LEFT"

	azurePathPrefix = "/"

	azureCommentParentRoot = 0

	azureCommentTypeText = 1

	azureThreadActive = 1

	azurePositionOffset = 1

	// azureSummaryIDJoin separates the thread id from the comment id: Azure
	// restarts comment ids at 1 on every thread.
	azureSummaryIDJoin = "/"

	azureStateCommented = "commented"
)

const (
	msgAzurePayload = "azure post payload unreadable"
	msgAzureLost    = "azure did not answer — the review may exist; check the PR before re-running"
	msgAzureNoHead  = "post failed: azure could not read the pull request head — nothing was written"
	msgAzureStale   = "post failed: the pull request head moved since fetch (review covers %s, live HEAD is %s) — " +
		"an azure thread carries no commit pin, so it would comment on code this review never covered; " +
		"re-fetch and re-run"
	msgAzureNoCommit = "post failed: the payload carries no commit_id — azure would anchor on the " +
		"current head instead of the reviewed one; re-fetch to record the head"
	msgAzureNoHunks = "post failed: azure could not read the bundle hunk index — nothing was written"
	msgAzureDropped = "azure anchors need a path, a body, and a numeric line — %d finding(s) withheld from the review"
	msgAzureSide    = "azure cannot anchor a comment on the side the change does not have for that file — " +
		"%d finding(s) withheld at submit"
	msgAzureMulti = "azure anchors are single-line — %d multi-line anchor(s) anchored at their end line"
	msgAzureBody  = "post failed: azure could not stage the request body file — nothing was written"
	msgAzureEvent = "post failed: azure has no review event named %q — post a comment or a request " +
		"for changes; azure takes no approval write"
	msgAzureSummaryID = "azure summary comment handle %q is not thread/comment — refusing to patch an " +
		"unaddressed comment"
)

const (
	hunkSideNew = "NEW"
	hunkSideOld = "OLD"
)

type azureHost struct{}

func (azureHost) tool() string { return toolAz }

func (azureHost) auth(env map[string]string) *core.RefusalError {
	return azure.Auth(env)
}

func azureRefusalOf(ref *core.RefusalError) *core.RefusalError {
	return &core.RefusalError{Code: ref.Code, Message: core.Msgf("%s", core.Trusted(ref.Message))}
}

type azurePostPayload struct {
	body     string
	event    string
	rawEvent string
	commitID string
	comments []azureComment
	warnings []string
}

type azureComment struct {
	path  string
	body  string
	left  bool
	line  int
	start int
}

type azurePull struct {
	head    string
	htmlURL string
}

func (azureHost) post(ctx context.Context, cmdr Commander, env map[string]string,
	_ core.HostCapabilities, repo, pr, dir, payload string,
) postAttempt {
	target, ref := azure.Resolve(env, repo, pr)
	if ref != nil {
		return postRefusal(dir, ref.Message, nil)
	}
	sides, herr := azureSideIndex(dir)
	if herr != nil {
		return postRefusal(dir, msgAzureNoHunks, nil)
	}
	part, ok := parseAzurePayload(payload, sides)
	if !ok {
		return postFailure(dir, msgAzurePayload, false, nil)
	}
	live, attempt, ok := azurePostHead(ctx, cmdr, target, &part, dir)
	if !ok {
		return attempt
	}
	landed, links, attempt, ok := azureInlineThreads(ctx, cmdr, target, &part, dir)
	if !ok {
		return attempt
	}
	summary, attempt, ok := azureSummaryLeg(ctx, cmdr, target, &part, landed, dir)
	if !ok {
		return attempt
	}
	resAttempt := postAccepted(dir, azureReceiptObject(&live, &summary), "", part.warnings)
	resAttempt.inlineLinks = links
	return resAttempt
}

type azureCreatedThread struct {
	id        string
	commentID string
	body      string
	published string
	updated   string
}

func azureReadArgv(url string) []string {
	return []string{
		toolAz, azRestCmd, "--method", azMethodGet,
		azFlagResource, azResourceDevOps, azFlagURL, url,
	}
}

func azureBodyArgv(method, url, body string) (argv []string, cleanup func(), err error) {
	dir, err := os.MkdirTemp("", "verdict-azure-")
	if err != nil {
		return nil, nil, jq.Sealed("azure body dir", err)
	}
	cleanup = func() { _ = storepath.RemoveAll(dir) }
	path := filepath.Join(dir, "body.json")
	if werr := os.WriteFile(path, []byte(body), azureBodyFileMode); werr != nil {
		cleanup()
		return nil, nil, jq.Sealed("azure body file", werr)
	}
	return []string{
		toolAz, azRestCmd, "--method", method, azFlagResource, azResourceDevOps, azFlagURL, url,
		azFlagHeader, azJSONHeader, azFlagBody, azBodyFilePrefix + path,
	}, cleanup, nil
}

func azureCall(ctx context.Context, cmdr Commander, argv []string) (core.Result, error) {
	if cmdr == nil {
		return core.Result{}, errNoCommander
	}
	res, err := cmdr.Run(ctx, &core.Command{Argv: argv})
	if err != nil {
		return res, jq.Sealed("azure call", err)
	}
	return res, nil
}

func azureWrite(ctx context.Context, cmdr Commander, method, url, body string) (core.Result, error) {
	argv, cleanup, err := azureBodyArgv(method, url, body)
	if err != nil {
		return core.Result{}, err
	}
	defer cleanup()
	return azureCall(ctx, cmdr, argv)
}

func azureRead(ctx context.Context, cmdr Commander, url string) (body, stderr string, err error) {
	if cmdr == nil {
		return "", errNoCommander.Error(), errNoCommander
	}
	res, err := runReadRetry(ctx, cmdr, &core.Command{Argv: azureReadArgv(url)})
	if err != nil {
		return "", res.Stderr, err
	}
	if res.StdoutTruncated {
		return "", errThreadsTooLarge.Error(), errThreadsTooLarge
	}
	return res.Stdout, res.Stderr, nil
}

func azureFailureReason(res core.Result) string {
	if detail := firstReason(res.Stderr); detail != "" {
		return detail
	}
	if message := azureErrorMessage(res.Stdout); message != "" {
		return message
	}
	return "az exited " + strconv.Itoa(res.ExitCode)
}

func azureErrorMessage(body string) string {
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

func azurePostHead(
	ctx context.Context, cmdr Commander, target azure.Target,
	part *azurePostPayload, dir string,
) (azurePull, postAttempt, bool) {
	warnings := part.warnings
	if part.commitID == "" {
		return azurePull{}, postRefusal(dir, msgAzureNoCommit, warnings), false
	}
	if part.event == "" {
		return azurePull{}, postRefusal(dir, fmt.Sprintf(msgAzureEvent, part.rawEvent), warnings), false
	}
	live, attempt, ok := azurePullRead(ctx, cmdr, target, dir, warnings)
	if !ok {
		return azurePull{}, attempt, false
	}
	if live.head != part.commitID {
		stale := fmt.Sprintf(msgAzureStale, shortOrUnknown(part.commitID), shortOrUnknown(live.head))
		return azurePull{}, postRefusal(dir, stale, warnings), false
	}
	return live, postAttempt{}, true
}

func azurePullRead(
	ctx context.Context, cmdr Commander, target azure.Target,
	dir string, warnings []string,
) (azurePull, postAttempt, bool) {
	raw, stderr, err := azureRead(ctx, cmdr, target.PullURL())
	if err != nil {
		reason := msgAzureNoHead
		if detail := firstReason(stderr); detail != "" {
			reason += ": " + detail
		}
		return azurePull{}, postFailure(dir, reason, false, warnings), false
	}
	pull := azure.DecodePull(raw).Head()
	if pull == "" {
		return azurePull{}, postFailure(dir, msgAzureNoHead, false, warnings), false
	}
	return azurePull{head: pull, htmlURL: target.WebURL()}, postAttempt{}, true
}

func azureInlineThreads(
	ctx context.Context, cmdr Commander, target azure.Target,
	part *azurePostPayload, dir string,
) (int, []summaryInlineLink, postAttempt, bool) {
	links := make([]summaryInlineLink, 0, len(part.comments))
	warnings := part.warnings
	for k, c := range part.comments {
		created, attempt, ok := azureThreadWrite(ctx, cmdr, target.ThreadsURL(), azureInlineThreadBody(c),
			dir, warnings, k, len(part.comments))
		if !ok {
			return k, nil, attempt, false
		}
		links = append(links, azureInlineLink(target, c, &created))
	}
	return len(part.comments), links, postAttempt{}, true
}

func azureThreadWrite(
	ctx context.Context, cmdr Commander, url, body, dir string,
	warnings []string, landed, total int,
) (azureCreatedThread, postAttempt, bool) {
	partial := landed > 0
	warnings = append(slices.Clip(warnings), azureProgress(landed, total)...)
	argv, cleanup, cerr := azureBodyArgv(azMethodPost, url, body)
	if cerr != nil {
		return azureCreatedThread{}, postRefusal(dir, msgAzureBody, warnings), false
	}
	defer cleanup()
	res, err := azureCall(ctx, cmdr, argv)
	if err != nil {
		return azureCreatedThread{}, postFailure(dir, msgAzureLost, partial, warnings), false
	}
	if res.ExitCode != 0 {
		return azureCreatedThread{}, postFailure(dir, azureFailureReason(res), partial, warnings), false
	}
	created, ok := decodeAzureCreatedThread(res.Stdout)
	if !ok {
		return azureCreatedThread{}, postFailure(dir, msgAzurePayload, partial, warnings), false
	}
	return created, postAttempt{}, true
}

func azureProgress(landed, total int) []string {
	if landed == 0 {
		return nil
	}
	return []string{fmt.Sprintf(
		"azure post stopped after %d of %d anchored thread(s) — a re-run reposts them", landed, total)}
}

func decodeAzureCreatedThread(raw string) (azureCreatedThread, bool) {
	created, decoded := azure.DecodeCreated(raw)
	if !decoded {
		return azureCreatedThread{}, false
	}
	return azureCreatedThread{
		id:        strconv.Itoa(created.ID),
		commentID: strconv.Itoa(created.FirstCommentID()),
		body:      created.FirstCommentBody(),
		published: created.PublishedDate, updated: created.LastUpdatedDate,
	}, true
}

func azureInlineThreadBody(c azureComment) string {
	start := jq.NewObj("line", c.line, "offset", azurePositionOffset)
	end := jq.NewObj("line", c.line, "offset", azurePositionOffset)
	threadContext := jq.NewObj("filePath", azurePathPrefix+strings.TrimPrefix(c.path, azurePathPrefix))
	if c.left {
		threadContext.Set("leftFileStart", start)
		threadContext.Set("leftFileEnd", end)
	} else {
		threadContext.Set("rightFileStart", start)
		threadContext.Set("rightFileEnd", end)
	}
	return jq.NewObj(
		"comments", []any{azureThreadComment(c.body)},
		"status", azureThreadActive,
		"threadContext", threadContext,
	).MarshalPretty()
}

func azureThreadComment(body string) *jq.Obj {
	return jq.NewObj(
		"parentCommentId", azureCommentParentRoot,
		"content", body,
		"commentType", azureCommentTypeText,
	)
}

func azureSummaryThreadBody(body string) string {
	return jq.NewObj(
		"comments", []any{azureThreadComment(body)},
		"status", azureThreadActive,
	).MarshalPretty()
}

func azureInlineLink(target azure.Target, c azureComment, created *azureCreatedThread) summaryInlineLink {
	return summaryInlineLink{
		Path: c.path, Line: c.line, Body: c.body,
		URL: target.ThreadWebURL(created.id),
	}
}

func azureSummaryLeg(
	ctx context.Context, cmdr Commander, target azure.Target,
	part *azurePostPayload, posted int, dir string,
) (azureCreatedThread, postAttempt, bool) {
	if strings.TrimSpace(part.body) == "" {
		return azureCreatedThread{}, postAttempt{}, true
	}
	created, attempt, ok := azureThreadWrite(ctx, cmdr, target.ThreadsURL(),
		azureSummaryThreadBody(part.body), dir, part.warnings, posted, len(part.comments))
	if !ok {
		return azureCreatedThread{}, attempt, false
	}
	return created, postAttempt{}, true
}

func azureReceiptObject(pr *azurePull, summary *azureCreatedThread) string {
	state := azureStateCommented
	id, html, submitted := summary.id, pr.htmlURL, summary.published
	if id != "" {
		html = pr.htmlURL + "?discussionId=" + id
	}
	obj := jq.NewObj(
		"id", id,
		"state", state,
		"html_url", html,
		"submitted_at", submitted,
	)
	return strings.TrimRight(jq.PrettyOrdered(obj), "\n")
}

func azureSideIndex(dir string) (map[string]map[string]bool, error) {
	hs, err := hunks.Load(dir)
	if err != nil {
		return nil, jq.Sealed("read azure hunk index", err)
	}
	paths := map[string]map[string]bool{
		hunkSideNew: make(map[string]bool, len(hs)),
		hunkSideOld: make(map[string]bool, len(hs)),
	}
	for _, h := range hs {
		paths[h.Side][h.File] = true
	}
	return paths, nil
}

func parseAzurePayload(payload string, sides map[string]map[string]bool) (azurePostPayload, bool) {
	doc, err := jq.DecodeOrdered([]byte(payload))
	if err != nil {
		return azurePostPayload{}, false
	}
	obj, ok := doc.(*jq.Obj)
	if !ok || obj == nil {
		return azurePostPayload{}, false
	}
	rawEvent := orderedString(obj, "event")
	part := azurePostPayload{
		body:     orderedString(obj, fieldBody),
		rawEvent: rawEvent,
		commitID: orderedString(obj, "commit_id"),
	}
	switch rawEvent {
	case eventApprove, eventRequestChanges, eventComment:
		part.event = rawEvent
	default:
		part.event = ""
	}
	comments, _ := obj.Get(fieldComments)
	kept, losses := azureKeptComments(jq.Elements(comments), sides)
	part.comments = kept
	part.warnings = azureAnchorWarnings(losses)
	return part, true
}

type azureLosses struct {
	dropped int
	missing int
	multi   int
}

func azureKeptComments(raw []any, sides map[string]map[string]bool) ([]azureComment, azureLosses) {
	kept := make([]azureComment, 0, len(raw))
	var losses azureLosses
	for _, el := range raw {
		comment, ok := azureCommentOf(el)
		switch {
		case !ok:
			losses.dropped++
		case !azureSidePresent(comment, sides):
			losses.missing++
		default:
			if comment.start > 0 && comment.start != comment.line {
				losses.multi++
			}
			kept = append(kept, comment)
		}
	}
	return kept, losses
}

func azureSidePresent(c azureComment, sides map[string]map[string]bool) bool {
	side := hunkSideNew
	if c.left {
		side = hunkSideOld
	}
	if !sides[hunkSideNew][c.path] && !sides[hunkSideOld][c.path] {
		return true
	}
	return sides[side][c.path]
}

func azureCommentOf(raw any) (azureComment, bool) {
	m, ok := raw.(*jq.Obj)
	if !ok || m == nil {
		return azureComment{}, false
	}
	comment := azureComment{
		path:  azurePath(orderedString(m, fieldPath)),
		body:  orderedString(m, fieldBody),
		left:  strings.EqualFold(orderedString(m, fieldSide), azureSideLeft),
		line:  orderedInt(m, fieldLine),
		start: orderedInt(m, fieldStartLine),
	}
	if comment.path == "" || comment.body == "" || comment.line <= 0 {
		return azureComment{}, false
	}
	return comment, true
}

func azurePath(path string) string {
	for _, prefix := range []string{"a/", "b/"} {
		if rest, ok := strings.CutPrefix(path, prefix); ok {
			return rest
		}
	}
	return path
}

func azureAnchorWarnings(losses azureLosses) []string {
	var warnings []string
	for _, loss := range []struct {
		message string
		n       int
	}{
		{message: msgAzureDropped, n: losses.dropped},
		{message: msgAzureSide, n: losses.missing},
		{message: msgAzureMulti, n: losses.multi},
	} {
		if loss.n > 0 {
			warnings = append(warnings, fmt.Sprintf(loss.message, loss.n))
		}
	}
	return warnings
}

func (azureHost) liveSHA(ctx context.Context, cmdr Commander, env map[string]string, repo, pr string) (string, error) {
	target, ref := azure.Resolve(env, repo, pr)
	if ref != nil {
		return "", azureRefusalOf(ref)
	}
	raw, _, err := azureRead(ctx, cmdr, target.PullURL())
	if err != nil {
		return "", err
	}
	return azure.DecodePull(raw).Head(), nil
}

func (azureHost) selfLogin(ctx context.Context, cmdr Commander, env map[string]string) (threadscore.Identity, error) {
	org, ref := azure.Org(env)
	if ref != nil {
		return threadscore.Identity{}, azureRefusalOf(ref)
	}
	raw, _, err := azureRead(ctx, cmdr, azure.ConnectionDataURL(org))
	if err != nil {
		return threadscore.Identity{}, err
	}
	me, ok := azure.DecodeIdentity(raw)
	if !ok {
		return threadscore.Identity{}, shapeError("azure connection read carries no authenticated user")
	}
	return threadscore.Identity{Login: me.Name, ID: me.ID, ByID: true}, nil
}

// azureThreadList reads every thread on the pull request. Azure answers one
// `{count, value}` document with no next cursor.
func azureThreadList(ctx context.Context, cmdr Commander, target azure.Target) ([]map[string]any, error) {
	raw, _, err := azureRead(ctx, cmdr, target.ThreadsURL())
	if err != nil {
		return nil, err
	}
	items, ok := azure.DecodeThreads(raw)
	if !ok {
		return nil, shapeError("azure thread list unreadable")
	}
	return items, nil
}

func (azureHost) publication(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr string,
) (remotePublication, error) {
	target, ref := azure.Resolve(env, repo, pr)
	if ref != nil {
		return remotePublication{}, azureRefusalOf(ref)
	}
	raw, _, err := azureRead(ctx, cmdr, target.PullURL())
	if err != nil {
		return remotePublication{}, err
	}
	head := azure.DecodePull(raw).Head()
	items, err := azureThreadList(ctx, cmdr, target)
	if err != nil {
		return remotePublication{}, err
	}
	return azurePublication(items, head, target), nil
}

func azurePublication(items []map[string]any, head string, target azure.Target) remotePublication {
	var remote remotePublication
	for _, m := range items {
		azurePublicationItem(&remote, m, head, target)
	}
	return remote
}

func azurePublicationItem(remote *remotePublication, m map[string]any, head string, target azure.Target) {
	if azure.Deleted(m) || azure.System(m) {
		return
	}
	if !azure.Inline(m) {
		if body := azure.Body(m); body != "" {
			remote.reviews = append(remote.reviews, azureReviewOf(m, body))
		}
		return
	}
	if translated, ok := translateAzureInline(m, head, target); ok {
		remote.comments = append(remote.comments, translated)
	}
}

func azureReviewOf(m map[string]any, body string) liveReview {
	_, markerHead, _ := reviewMarker(body)
	return liveReview{
		body: body, commitID: markerHead,
		submittedAt: strOf(m["publishedDate"]), state: azureStateCommented,
	}
}

func translateAzureInline(m map[string]any, head string, target azure.Target) (map[string]any, bool) {
	anchor, ok := azure.AnchorOf(m)
	if !ok {
		return nil, false
	}
	body := azure.Body(m)
	if body == "" {
		return nil, false
	}
	translated := map[string]any{
		fieldPath: anchor.Path, fieldSide: anchor.Side, fieldLine: anchor.Start,
		fieldBody: body, "commit_id": head,
	}
	if id := azure.ThreadID(m); id != "" {
		translated[fieldID] = id
		translated["html_url"] = target.ThreadWebURL(id)
	}
	return translated, true
}

func (azureHost) listSummaryComments(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr string,
) ([]summaryRemoteComment, error) {
	target, ref := azure.Resolve(env, repo, pr)
	if ref != nil {
		return nil, azureRefusalOf(ref)
	}
	items, err := azureThreadList(ctx, cmdr, target)
	if err != nil {
		return nil, err
	}
	var out []summaryRemoteComment
	for _, m := range items {
		if comment, ok := azureSummaryComment(target, m); ok {
			out = append(out, comment)
		}
	}
	return out, nil
}

func azureSummaryComment(target azure.Target, m map[string]any) (summaryRemoteComment, bool) {
	if azure.Deleted(m) || azure.System(m) || azure.Inline(m) {
		return summaryRemoteComment{}, false
	}
	handle := azureSummaryID(azure.ThreadID(m), azure.CommentID(m))
	body := azure.Body(m)
	if handle == "" || body == "" {
		return summaryRemoteComment{}, false
	}
	return summaryRemoteComment{
		ID: handle, Author: azure.Author(m), Body: body,
		URL:       target.ThreadWebURL(azure.ThreadID(m)),
		CreatedAt: strOf(m["publishedDate"]),
		UpdatedAt: strOf(m["lastUpdatedDate"]),
	}, true
}

func azureSummaryID(threadID, commentID string) string {
	if threadID == "" || commentID == "" {
		return ""
	}
	return threadID + azureSummaryIDJoin + commentID
}

func splitAzureSummaryID(id string) (threadID, commentID string, ok bool) {
	threadID, commentID, ok = strings.Cut(id, azureSummaryIDJoin)
	if !ok || !positiveID(threadID) || !positiveID(commentID) {
		return "", "", false
	}
	return threadID, commentID, true
}

func positiveID(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n > 0
}

func (azureHost) createSummaryComment(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr, body string,
) (summaryRemoteComment, error) {
	target, ref := azure.Resolve(env, repo, pr)
	if ref != nil {
		return summaryRemoteComment{}, azureRefusalOf(ref)
	}
	if strings.TrimSpace(body) == "" {
		return summaryRemoteComment{}, shapeError(errEmptySummary)
	}
	res, err := azureWrite(ctx, cmdr, azMethodPost, target.ThreadsURL(), azureSummaryThreadBody(body))
	if err != nil {
		return summaryRemoteComment{}, err
	}
	if res.ExitCode != 0 {
		return summaryRemoteComment{}, shapeError(azureFailureReason(res))
	}
	return azureWrittenSummary(target, res.Stdout)
}

func (azureHost) updateSummaryComment(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr, commentID, body string,
) (summaryRemoteComment, error) {
	target, ref := azure.Resolve(env, repo, pr)
	if ref != nil {
		return summaryRemoteComment{}, azureRefusalOf(ref)
	}
	if strings.TrimSpace(body) == "" {
		return summaryRemoteComment{}, shapeError(errEmptySummary)
	}
	threadID, threadCommentID, ok := splitAzureSummaryID(commentID)
	if !ok {
		return summaryRemoteComment{}, shapeError(fmt.Sprintf(msgAzureSummaryID, commentID))
	}
	res, err := azureWrite(ctx, cmdr, azMethodPatch,
		target.ThreadCommentURL(threadID, threadCommentID), jq.NewObj("content", body).MarshalPretty())
	if err != nil {
		return summaryRemoteComment{}, err
	}
	if res.ExitCode != 0 {
		return summaryRemoteComment{}, shapeError(azureFailureReason(res))
	}
	updated, ok := decodeAzurePatch(res.Stdout)
	if !ok {
		return summaryRemoteComment{}, shapeError(msgAzurePayload)
	}
	return summaryRemoteComment{
		ID: commentID, Body: updated.body,
		URL:       target.ThreadWebURL(threadID),
		CreatedAt: updated.published, UpdatedAt: updated.updated,
	}, nil
}

func azureWrittenSummary(target azure.Target, raw string) (summaryRemoteComment, error) {
	created, ok := decodeAzureCreatedThread(raw)
	if !ok {
		return summaryRemoteComment{}, shapeError(msgAzurePayload)
	}
	return summaryRemoteComment{
		ID: azureSummaryID(created.id, created.commentID), Body: created.body,
		URL:       target.ThreadWebURL(created.id),
		CreatedAt: created.published, UpdatedAt: created.updated,
	}, nil
}

func decodeAzurePatch(raw string) (azureCreatedThread, bool) {
	var doc struct {
		Content         string `json:"content"`
		PublishedDate   string `json:"publishedDate"`
		LastUpdatedDate string `json:"lastUpdatedDate"`
		ID              int    `json:"id"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil || doc.ID <= 0 {
		return azureCreatedThread{}, false
	}
	return azureCreatedThread{
		commentID: strconv.Itoa(doc.ID), body: doc.Content,
		published: doc.PublishedDate, updated: doc.LastUpdatedDate,
	}, true
}

func (azureHost) postedInlineURLs(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr string, _ *jq.Obj,
) ([]summaryInlineLink, error) {
	target, ref := azure.Resolve(env, repo, pr)
	if ref != nil {
		return nil, azureRefusalOf(ref)
	}
	items, err := azureThreadList(ctx, cmdr, target)
	if err != nil {
		return nil, err
	}
	var out []summaryInlineLink
	for _, m := range items {
		anchor, ok := azure.AnchorOf(m)
		if !ok || azure.Deleted(m) {
			continue
		}
		out = append(out, summaryInlineLink{
			Path: anchor.Path, Body: azure.Body(m),
			URL: target.ThreadWebURL(azure.ThreadID(m)), Line: anchor.Start,
		})
	}
	return out, nil
}
