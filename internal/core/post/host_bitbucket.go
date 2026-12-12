package postcore

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/bitbucket"
	"github.com/stainless-code/verdict/internal/core"
	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/curlauth"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/untrusted"
)

// Bitbucket Cloud has no CLI: every read and write is one API call through
// `curl`. It takes no atomic review, and its approval carries no commit pin.
const (
	bitbucketSideLeft = "LEFT"

	bitbucketFlagFollow = "-sfL"

	fieldID = "id"

	bitbucketStateCommented = "commented"

	bitbucketStatusOKMin = 200
	bitbucketStatusOKMax = 299

	bitbucketMaxCommentPages = 1000
)

const (
	msgBitbucketPayload     = "bitbucket post payload unreadable"
	msgBitbucketLost        = "bitbucket did not answer — the review may exist; check the PR before re-running"
	msgBitbucketDropped     = "bitbucket anchors need a path, numeric line, and body — %d finding(s) withheld from the review"
	msgBitbucketDeleted     = "bitbucket cannot anchor a comment on a file the change deletes — %d finding(s) withheld at submit"
	msgBitbucketMulti       = "bitbucket anchors are single-line — %d multi-line anchor(s) anchored at their end line"
	msgBitbucketConfig      = "post failed: bitbucket could not stage the curl credential file — nothing was written"
	msgBitbucketNoHead      = "post failed: bitbucket could not read the PR head — nothing was written"
	msgBitbucketHeadUnknown = "post failed: bitbucket abbreviates the PR head and it could not be resolved " +
		"to a full commit hash, so an approval cannot be tied to the reviewed code — re-run, or approve on the host"
	msgBitbucketHeadSpelling = "post failed: the bundle and the host spell the PR head differently (one abbreviated, " +
		"one in full), so a retry could not tell which comments already landed — re-fetch and re-run"
	msgBitbucketStale = "post failed: the PR head moved since fetch (review covers %s, live HEAD is %s) — " +
		"a Bitbucket approval carries no commit pin, so it would approve code this review never covered; " +
		"re-fetch and re-run"
	msgBitbucketNoCommit = "post failed: the payload carries no commit_id — bitbucket would approve the " +
		"current head instead of the reviewed one; re-fetch to record the head"
	msgBitbucketNoHunks = "post failed: bitbucket could not read the bundle hunk index — nothing was written"
	msgBitbucketEvent   = "post failed: bitbucket has no review event named %q — post a comment, an approval, " +
		"or nothing; a request for changes posts as findings plus a summary note"
)

type bitbucketHost struct{}

func (bitbucketHost) tool() string { return toolCurl }

func (bitbucketHost) auth(env map[string]string) *core.RefusalError {
	return bitbucket.Auth(env)
}

func bitbucketRefusalOf(ref *core.RefusalError) *core.RefusalError {
	return &core.RefusalError{Code: ref.Code, Message: core.Msgf("%s", core.Trusted(ref.Message))}
}

type bitbucketPostPayload struct {
	body     string
	event    string
	rawEvent string
	commitID string
	comments []bitbucketComment
	warnings []string
}

type bitbucketComment struct {
	path  string
	body  string
	left  bool
	line  int
	start int
}

type bitbucketHTTP struct {
	body   string
	status int
}

func (bitbucketHost) post(ctx context.Context, cmdr Commander, env map[string]string,
	caps core.HostCapabilities, repo, pr, dir, payload string,
) postAttempt {
	auth, base, ref := bitbucket.Resolve(env, repo, pr)
	if ref != nil {
		return postRefusal(dir, ref.Message, nil)
	}
	newSide, lerr := bitbucketNewSidePaths(dir)
	if lerr != nil {
		return postRefusal(dir, msgBitbucketNoHunks, nil)
	}
	part, ok := parseBitbucketPayload(payload, newSide)
	if !ok {
		return postFailure(dir, msgBitbucketPayload, false, nil)
	}
	live, attempt, ok := bitbucketPostHead(ctx, cmdr, auth, base, &part, dir)
	if !ok {
		return attempt
	}
	posted, links, attempt, ok := bitbucketInlineComments(ctx, cmdr, auth, base, &part, dir, part.warnings)
	if !ok {
		return attempt
	}
	summary, attempt, ok := bitbucketSummaryLeg(ctx, cmdr, auth, base, &part, posted, dir, part.warnings)
	if !ok {
		return attempt
	}
	approved, attempt, ok := bitbucketApproveLeg(ctx, cmdr, auth, base, caps, &part, dir, part.warnings)
	if !ok {
		return attempt
	}
	resAttempt := postAccepted(dir, bitbucketReceiptObject(&live, &summary, approved), "", part.warnings)
	resAttempt.inlineLinks = links
	return resAttempt
}

func bitbucketPostHead(
	ctx context.Context, cmdr Commander, auth curlauth.Credential, base string,
	part *bitbucketPostPayload, dir string,
) (bitbucketPR, postAttempt, bool) {
	warnings := part.warnings
	if part.commitID == "" {
		return bitbucketPR{}, postRefusal(dir, msgBitbucketNoCommit, warnings), false
	}
	if part.event == "" {
		return bitbucketPR{}, postRefusal(dir, fmt.Sprintf(msgBitbucketEvent, part.rawEvent), warnings), false
	}
	live, attempt, ok := bitbucketPRRead(ctx, cmdr, auth, base, dir, warnings)
	if !ok {
		return bitbucketPR{}, attempt, false
	}
	if attempt, ok := bitbucketCheckHead(part, live.head, dir); !ok {
		return bitbucketPR{}, attempt, false
	}
	return live, postAttempt{}, true
}

func bitbucketCheckHead(part *bitbucketPostPayload, head, dir string) (postAttempt, bool) {
	if part.event == eventApprove && !bitbucket.WholeHash(head) {
		return postRefusal(dir, msgBitbucketHeadUnknown, part.warnings), false
	}
	if part.event == eventApprove && head != part.commitID {
		stale := fmt.Sprintf(msgBitbucketStale, shortOrUnknown(part.commitID), shortOrUnknown(head))
		return postRefusal(dir, stale, part.warnings), false
	}
	if bitbucketHeadSpelling(part.commitID, head) != nil {
		return postRefusal(dir, msgBitbucketHeadSpelling, part.warnings), false
	}
	return postAttempt{}, true
}

func bitbucketHeadSpelling(bundle, live string) *core.RefusalError {
	if bitbucket.WholeHash(bundle) == bitbucket.WholeHash(live) {
		return nil
	}
	return &core.RefusalError{Code: codePostFailed, Message: msgBitbucketHeadSpelling}
}

type bitbucketPR struct {
	head    string
	htmlURL string
}

func bitbucketPRRead(
	ctx context.Context, cmdr Commander, auth curlauth.Credential,
	base, dir string, warnings []string,
) (bitbucketPR, postAttempt, bool) {
	raw, stderr, err := bitbucketRead(ctx, cmdr, auth, base)
	if err != nil {
		reason := msgBitbucketNoHead
		if detail := firstReason(stderr); detail != "" {
			reason += ": " + detail
		}
		return bitbucketPR{}, postFailure(dir, reason, false, warnings), false
	}
	short := bitbucket.DecodePull(raw).Source.Commit.Hash
	if short == "" {
		return bitbucketPR{}, postFailure(dir, msgBitbucketNoHead, false, warnings), false
	}
	head, err := bitbucketHeadRead(ctx, cmdr, auth, base, raw)
	if err != nil {
		head = short
	}
	return bitbucketPR{head: head, htmlURL: bitbucket.DecodePullHTML(raw)}, postAttempt{}, true
}

func shortOrUnknown(sha string) string {
	if sha == "" {
		return "unknown"
	}
	return untrusted.Line(readcommon.ShortSHA(sha))
}

func bitbucketInlineComments(
	ctx context.Context, cmdr Commander, auth curlauth.Credential, base string,
	part *bitbucketPostPayload, dir string, warnings []string,
) (int, []summaryInlineLink, postAttempt, bool) {
	links := make([]summaryInlineLink, 0, len(part.comments))
	for k, c := range part.comments {
		body := bitbucketInlineBody(c)
		created, attempt, ok := bitbucketCommentWrite(ctx, cmdr, auth, base+bitbucket.CommentsPath, body,
			dir, warnings, k, len(part.comments))
		if !ok {
			return k, nil, attempt, false
		}
		links = append(links, bitbucketInlineLink(c, &created))
	}
	return len(part.comments), links, postAttempt{}, true
}

func bitbucketInlineBody(c bitbucketComment) string {
	inline := jq.NewObj(fieldPath, c.path)
	if c.left {
		inline.Set("from", c.line)
	} else {
		inline.Set("to", c.line)
	}
	return jq.NewObj("content", jq.NewObj("raw", c.body), "inline", inline).MarshalPretty()
}

func bitbucketInlineLink(c bitbucketComment, created *bitbucket.Comment) summaryInlineLink {
	link := summaryInlineLink{Path: c.path, Line: c.line, Body: c.body}
	if created.Links.HTML.Href != "" {
		link.URL = created.Links.HTML.Href
	}
	return link
}

func bitbucketSummaryLeg(
	ctx context.Context, cmdr Commander, auth curlauth.Credential, base string,
	part *bitbucketPostPayload, posted int, dir string, warnings []string,
) (bitbucket.Comment, postAttempt, bool) {
	if strings.TrimSpace(part.body) == "" {
		return bitbucket.Comment{}, postAttempt{}, true
	}
	body := jq.NewObj("content", jq.NewObj("raw", part.body)).MarshalPretty()
	created, attempt, ok := bitbucketCommentWrite(ctx, cmdr, auth, base+bitbucket.CommentsPath, body,
		dir, warnings, posted, len(part.comments))
	if !ok {
		return bitbucket.Comment{}, attempt, false
	}
	return created, postAttempt{}, true
}

func bitbucketApproveLeg(
	ctx context.Context, cmdr Commander, auth curlauth.Credential, base string,
	caps core.HostCapabilities, part *bitbucketPostPayload, dir string, warnings []string,
) (bool, postAttempt, bool) {
	if part.event != eventApprove || !caps.Approve {
		return false, postAttempt{}, true
	}
	landed := len(part.comments)
	if _, attempt, ok := bitbucketApproveCall(ctx, cmdr, auth, base, dir, warnings, landed, len(part.comments)); !ok {
		return false, attempt, false
	}
	return true, postAttempt{}, true
}

func bitbucketApproveCall(
	ctx context.Context, cmdr Commander, auth curlauth.Credential, base, dir string,
	warnings []string, landed, total int,
) (bitbucketHTTP, postAttempt, bool) {
	argv, cleanup, cerr := bitbucketMethodArgv(auth, methodPost, base+bitbucket.ApprovePath)
	if cerr != nil {
		return bitbucketHTTP{}, postRefusal(dir, msgBitbucketConfig, warnings), false
	}
	defer cleanup()
	res, err := bitbucketCall(ctx, cmdr, argv, `{}`)
	if err != nil {
		return bitbucketHTTP{}, postFailure(dir, msgBitbucketLost, landed > 0,
			append(warnings, bitbucketProgress(landed, total)...)), false
	}
	answer, ok := parseBitbucketResponse(res.Stdout)
	if !ok {
		return bitbucketHTTP{}, postFailure(dir, msgBitbucketLost, landed > 0,
			append(warnings, bitbucketProgress(landed, total)...)), false
	}
	if !bitbucketOK(answer.status) {
		return bitbucketHTTP{}, postFailure(dir, bitbucketFailureReason(res, answer), landed > 0,
			append(warnings, bitbucketProgress(landed, total)...)), false
	}
	return answer, postAttempt{}, true
}

func bitbucketCommentWrite(
	ctx context.Context, cmdr Commander, auth curlauth.Credential, url, body, dir string,
	warnings []string, landed, total int,
) (bitbucket.Comment, postAttempt, bool) {
	argv, cleanup, cerr := bitbucketMethodArgv(auth, methodPost, url)
	if cerr != nil {
		return bitbucket.Comment{}, postRefusal(dir, msgBitbucketConfig, warnings), false
	}
	defer cleanup()
	res, err := bitbucketCall(ctx, cmdr, argv, body)
	partial := landed > 0
	warnings = append(warnings, bitbucketProgress(landed, total)...)
	if err != nil {
		return bitbucket.Comment{}, postFailure(dir, msgBitbucketLost, partial, warnings), false
	}
	answer, ok := parseBitbucketResponse(res.Stdout)
	if !ok {
		return bitbucket.Comment{}, postFailure(dir, msgBitbucketLost, partial, warnings), false
	}
	if !bitbucketOK(answer.status) {
		return bitbucket.Comment{}, postFailure(dir, bitbucketFailureReason(res, answer), partial, warnings), false
	}
	created, decoded := bitbucket.DecodeComment(answer.body)
	if !decoded {
		return bitbucket.Comment{}, postFailure(dir, msgBitbucketPayload, partial, warnings), false
	}
	return created, postAttempt{}, true
}

func bitbucketOK(status int) bool {
	return status >= bitbucketStatusOKMin && status <= bitbucketStatusOKMax
}

func bitbucketProgress(landed, total int) []string {
	if landed == 0 {
		return nil
	}
	return []string{fmt.Sprintf(
		"bitbucket post stopped after %d of %d anchored comment(s) — a re-run reposts them", landed, total)}
}

func bitbucketFailureReason(res core.Result, answer bitbucketHTTP) string {
	if message := bitbucketMessage(answer.body); message != "" {
		return message
	}
	if res.Stderr != "" {
		return strings.TrimSpace(res.Stderr)
	}
	return "HTTP " + strconv.Itoa(answer.status)
}

func bitbucketMessage(body string) string {
	doc, err := jq.Decode([]byte(body))
	if err != nil {
		return ""
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return ""
	}
	if msg := jq.StrOf(m["message"]); msg != "" {
		return msg
	}
	return jq.StrOf(m["error"])
}

// parseBitbucketResponse reads the status code out of the last status line of
// one `curl -i` document: a proxy's tunnel answer comes first.
func parseBitbucketResponse(raw string) (bitbucketHTTP, bool) {
	head, body := curlauth.FinalResponse(strings.ReplaceAll(raw, "\r\n", "\n"))
	fields := strings.Fields(strings.SplitN(head, "\n", 2)[0])
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/") {
		return bitbucketHTTP{}, false
	}
	status, err := strconv.Atoi(fields[1])
	if err != nil || status < statusMin || status > statusMax {
		return bitbucketHTTP{}, false
	}
	return bitbucketHTTP{status: status, body: body}, true
}

// bitbucketMethodArgv is one write a Bitbucket post makes. `-i` carries the
// status line and the host's own error body where `-f` would throw both away
// on 4xx.
func bitbucketMethodArgv(auth curlauth.Credential, method, url string) (argv []string, cleanup func(), err error) {
	argv, cleanup, err = auth.FileArgv(curlShowStatus, curlInclude, "-H", curlJSONHeader,
		curlRequest, method, curlDataBinary, curlStdin, url)
	if err != nil {
		return nil, nil, jq.Sealed("bitbucket credential file", err)
	}
	return append([]string{toolCurl}, argv...), cleanup, nil
}

func bitbucketReadArgv(auth curlauth.Credential, url string) (argv []string, stdin string) {
	argv, stdin = auth.StdinArgv("-sf", url)
	return append([]string{toolCurl}, argv...), stdin
}

func bitbucketFollowArgv(auth curlauth.Credential, url string) (argv []string, stdin string) {
	argv, stdin = auth.StdinArgv(bitbucketFlagFollow, url)
	return append([]string{toolCurl}, argv...), stdin
}

func bitbucketCall(ctx context.Context, cmdr Commander, argv []string, body string) (core.Result, error) {
	cmd := &core.Command{Argv: argv}
	if body != "" {
		cmd.Stdin = strings.NewReader(body)
	}
	res, err := cmdr.Run(ctx, cmd)
	if err != nil {
		return res, jq.Sealed("bitbucket call", err)
	}
	return res, nil
}

func bitbucketRead(ctx context.Context, cmdr Commander, auth curlauth.Credential, url string) (body, stderr string, err error) {
	if cmdr == nil {
		return "", errNoCommander.Error(), errNoCommander
	}
	argv, stdin := bitbucketReadArgv(auth, url)
	return bitbucketCapture(ctx, cmdr, argv, stdin)
}

func bitbucketCapture(ctx context.Context, cmdr Commander, argv []string, stdin string) (body, stderr string, err error) {
	res, err := runReadRetry(ctx, cmdr, &core.Command{Argv: argv, Stdin: strings.NewReader(stdin)})
	if err != nil {
		return "", res.Stderr, err
	}
	if res.StdoutTruncated {
		return "", errThreadsTooLarge.Error(), errThreadsTooLarge
	}
	return res.Stdout, res.Stderr, nil
}

func bitbucketFollowRead(ctx context.Context, cmdr Commander, auth curlauth.Credential, url string) (body, stderr string, err error) {
	if cmdr == nil {
		return "", errNoCommander.Error(), errNoCommander
	}
	argv, stdin := bitbucketFollowArgv(auth, url)
	return bitbucketCapture(ctx, cmdr, argv, stdin)
}

func bitbucketSelfLogin(ctx context.Context, cmdr Commander, auth curlauth.Credential) (threadscore.Identity, error) {
	raw, _, err := bitbucketRead(ctx, cmdr, auth, bitbucket.UserURL())
	if err != nil {
		return threadscore.Identity{}, err
	}
	user, ok := bitbucket.DecodeUser(raw)
	if !ok || user.Login() == "" {
		return threadscore.Identity{}, shapeError("bitbucket user read unreadable")
	}
	return threadscore.Identity{Login: user.Login(), ID: user.UUID, ByID: true}, nil
}

func bitbucketCommentList(ctx context.Context, cmdr Commander, auth curlauth.Credential, base string) ([]map[string]any, error) {
	items, _, err := bitbucketList(ctx, cmdr, auth, base, bitbucket.CommentsURL(base))
	return items, err
}

func (bitbucketHost) liveSHA(ctx context.Context, cmdr Commander, env map[string]string, repo, pr string) (string, error) {
	auth, base, ref := bitbucket.Resolve(env, repo, pr)
	if ref != nil {
		return "", bitbucketRefusalOf(ref)
	}
	raw, _, err := bitbucketRead(ctx, cmdr, auth, base)
	if err != nil {
		return "", err
	}
	return bitbucketHeadRead(ctx, cmdr, auth, base, raw)
}

func (bitbucketHost) selfLogin(ctx context.Context, cmdr Commander, env map[string]string) (threadscore.Identity, error) {
	auth, _, ref := bitbucket.APIBase(env)
	if ref != nil {
		return threadscore.Identity{}, bitbucketRefusalOf(ref)
	}
	return bitbucketSelfLogin(ctx, cmdr, auth)
}

func bitbucketCommentSkipped(m map[string]any) bool {
	if deleted, ok := m["deleted"].(bool); ok && deleted {
		return true
	}
	pending, ok := m["pending"].(bool)
	return ok && pending
}

func (bitbucketHost) publication(ctx context.Context, cmdr Commander, env map[string]string, repo, pr string) (remotePublication, error) {
	auth, base, ref := bitbucket.Resolve(env, repo, pr)
	if ref != nil {
		return remotePublication{}, bitbucketRefusalOf(ref)
	}
	raw, _, err := bitbucketRead(ctx, cmdr, auth, base)
	if err != nil {
		return remotePublication{}, err
	}
	head, herr := bitbucketHeadRead(ctx, cmdr, auth, base, raw)
	if herr != nil {
		head = bitbucket.DecodePull(raw).Source.Commit.Hash
	}
	items, err := bitbucketCommentList(ctx, cmdr, auth, base)
	if err != nil {
		return remotePublication{}, err
	}
	remote := bitbucketPublication(items, head)
	remote.head = head
	return remote, nil
}

func bitbucketPublication(items []map[string]any, head string) remotePublication {
	var remote remotePublication
	for _, m := range items {
		bitbucketPublicationItem(&remote, m, head)
	}
	return remote
}

func bitbucketPublicationItem(remote *remotePublication, m map[string]any, head string) {
	if bitbucketCommentSkipped(m) {
		return
	}
	if bitbucket.IsInline(m) {
		if translated, ok := translateBitbucketInline(m, head); ok {
			remote.comments = append(remote.comments, translated)
		}
		return
	}
	remote.reviews = append(remote.reviews, bitbucketReviewOf(m))
}

func translateBitbucketInline(m map[string]any, head string) (map[string]any, bool) {
	inline, ok := m["inline"].(map[string]any)
	if !ok || inline == nil || bitbucketInlineOutdated(inline) {
		return nil, false
	}
	path, side, line, ok := bitbucketInlinePlaceable(inline, bitbucket.CommentBody(m))
	if !ok {
		return nil, false
	}
	translated := map[string]any{
		fieldPath: path, fieldSide: side, fieldLine: line,
		fieldBody: bitbucket.CommentBody(m), "commit_id": head,
		fieldID: m[fieldID],
	}
	if url := bitbucketCommentURL(m); url != "" {
		translated["html_url"] = url
	}
	return translated, true
}

func bitbucketInlineOutdated(inline map[string]any) bool {
	outdated, ok := inline["outdated"].(bool)
	return ok && outdated
}

func bitbucketInlinePlaceable(inline map[string]any, body string) (string, string, int, bool) {
	path, ok := inline["path"].(string)
	if !ok || path == "" || body == "" {
		return "", "", 0, false
	}
	side, line := bitbucketInlineSide(inline)
	if line <= 0 {
		return "", "", 0, false
	}
	return path, side, line, true
}

func bitbucketInlineSide(inline map[string]any) (string, int) {
	if to, ok := inline["to"].(float64); ok && to > 0 {
		return "RIGHT", int(to)
	}
	from, ok := inline["from"].(float64)
	if !ok {
		return "LEFT", 0
	}
	return "LEFT", int(from)
}

func bitbucketReviewOf(m map[string]any) liveReview {
	body := bitbucket.CommentBody(m)
	_, head, _ := reviewMarker(body)
	return liveReview{
		body: body, commitID: head,
		submittedAt: strOf(m["created_on"]), state: bitbucketStateCommented,
	}
}

func bitbucketCommentURL(m map[string]any) string {
	links, ok := m["links"].(map[string]any)
	if !ok || links == nil {
		return ""
	}
	html, ok := links["html"].(map[string]any)
	if !ok || html == nil {
		return ""
	}
	href, ok := html["href"].(string)
	if !ok {
		return ""
	}
	return href
}

func strOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func bitbucketReceiptObject(pr *bitbucketPR, summary *bitbucket.Comment, approved bool) string {
	state := bitbucketStateCommented
	if approved {
		state = "approved"
	}
	id := summary.RemoteID
	html := pr.htmlURL
	if summary.Links.HTML.Href != "" && html == "" {
		html = summary.Links.HTML.Href
	}
	obj := jq.NewObj(
		fieldID, id,
		"state", state,
		"html_url", html,
		"submitted_at", summary.Created,
	)
	return strings.TrimRight(jq.PrettyOrdered(obj), newline)
}

func (bitbucketHost) listSummaryComments(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr string,
) ([]summaryRemoteComment, error) {
	auth, base, ref := bitbucket.Resolve(env, repo, pr)
	if ref != nil {
		return nil, bitbucketRefusalOf(ref)
	}
	items, err := bitbucketCommentList(ctx, cmdr, auth, base)
	if err != nil {
		return nil, err
	}
	var out []summaryRemoteComment
	for _, m := range items {
		if bitbucket.IsInline(m) {
			continue
		}
		if c, ok := decodeBitbucketSummary(m); ok {
			out = append(out, c)
		}
	}
	return out, nil
}

func (bitbucketHost) createSummaryComment(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr, body string,
) (summaryRemoteComment, error) {
	auth, base, ref := bitbucket.Resolve(env, repo, pr)
	if ref != nil {
		return summaryRemoteComment{}, bitbucketRefusalOf(ref)
	}
	return bitbucketSummaryWrite(ctx, cmdr, auth, methodPost, base+bitbucket.CommentsPath, body)
}

func (bitbucketHost) updateSummaryComment(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr, commentID, body string,
) (summaryRemoteComment, error) {
	auth, base, ref := bitbucket.Resolve(env, repo, pr)
	if ref != nil {
		return summaryRemoteComment{}, bitbucketRefusalOf(ref)
	}
	return bitbucketSummaryWrite(ctx, cmdr, auth, methodPut, base+bitbucket.CommentsPath+"/"+commentID, body)
}

func decodeBitbucketSummary(m map[string]any) (summaryRemoteComment, bool) {
	id := bitbucket.CommentID(m)
	if id == "" {
		return summaryRemoteComment{}, false
	}
	return summaryRemoteComment{
		ID:        id,
		Author:    bitbucket.CommentAuthor(m),
		Body:      bitbucket.CommentBody(m),
		URL:       bitbucketCommentURL(m),
		CreatedAt: strOf(m["created_on"]),
		UpdatedAt: strOf(m["updated_on"]),
	}, true
}

func bitbucketSummaryWrite(ctx context.Context, cmdr Commander, auth curlauth.Credential,
	method, url, body string,
) (summaryRemoteComment, error) {
	if strings.TrimSpace(body) == "" {
		return summaryRemoteComment{}, shapeError(errEmptySummary)
	}
	if cmdr == nil {
		return summaryRemoteComment{}, errNoCommander
	}
	argv, cleanup, err := bitbucketMethodArgv(auth, method, url)
	if err != nil {
		return summaryRemoteComment{}, err
	}
	defer cleanup()
	res, callErr := bitbucketCall(ctx, cmdr, argv, jq.NewObj("content", jq.NewObj("raw", body)).MarshalPretty())
	if callErr != nil {
		return summaryRemoteComment{}, callErr
	}
	answer, ok := parseBitbucketResponse(res.Stdout)
	if !ok {
		return summaryRemoteComment{}, shapeError(msgBitbucketLost)
	}
	if !bitbucketOK(answer.status) {
		return summaryRemoteComment{}, shapeError(bitbucketFailureReason(res, answer))
	}
	created, decoded := bitbucket.DecodeComment(answer.body)
	if !decoded {
		return summaryRemoteComment{}, shapeError(msgBitbucketPayload)
	}
	return summaryRemoteComment{
		ID:        strconv.Itoa(created.RemoteID),
		Author:    "",
		Body:      created.Content.Raw,
		URL:       created.Links.HTML.Href,
		CreatedAt: created.Created,
		UpdatedAt: created.Updated,
	}, nil
}

func (bitbucketHost) postedInlineURLs(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr string, _ *jq.Obj,
) ([]summaryInlineLink, error) {
	auth, base, ref := bitbucket.Resolve(env, repo, pr)
	if ref != nil {
		return nil, bitbucketRefusalOf(ref)
	}
	items, err := bitbucketCommentList(ctx, cmdr, auth, base)
	if err != nil {
		return nil, err
	}
	_, publication := items, bitbucketPublication(items, "")
	var out []summaryInlineLink
	for _, m := range publication.comments {
		out = append(out, summaryInlineLink{
			Path: strOf(m[fieldPath]),
			Body: strOf(m["body"]),
			URL:  strOf(m["html_url"]),
			Line: intFromAny(m[fieldLine]),
		})
	}
	return out, nil
}

func parseBitbucketPayload(payload string, newSide map[string]bool) (bitbucketPostPayload, bool) {
	doc, err := jq.DecodeOrdered([]byte(payload))
	if err != nil {
		return bitbucketPostPayload{}, false
	}
	obj, ok := doc.(*jq.Obj)
	if !ok || obj == nil {
		return bitbucketPostPayload{}, false
	}
	rawEvent := orderedString(obj, "event")
	part := bitbucketPostPayload{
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
	kept, losses := bitbucketKeptComments(jq.Elements(comments), newSide)
	part.comments = kept
	part.warnings = bitbucketAnchorWarnings(losses)
	return part, true
}

type bitbucketLosses struct {
	dropped int
	deleted int
	multi   int
}

type bitbucketClass int

const (
	bitbucketKeep bitbucketClass = iota
	bitbucketDrop
	bitbucketDelete
)

func bitbucketKeptComments(raw []any, newSide map[string]bool) ([]bitbucketComment, bitbucketLosses) {
	kept := make([]bitbucketComment, 0, len(raw))
	var losses bitbucketLosses
	for _, el := range raw {
		comment, class := classifyBitbucketComment(el, newSide)
		switch class {
		case bitbucketDrop:
			losses.dropped++
		case bitbucketDelete:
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

func classifyBitbucketComment(raw any, newSide map[string]bool) (bitbucketComment, bitbucketClass) {
	comment, ok := bitbucketCommentOf(raw)
	switch {
	case !ok:
		return bitbucketComment{}, bitbucketDrop
	case comment.left && !newSide[comment.path]:
		return bitbucketComment{}, bitbucketDelete
	default:
		return comment, bitbucketKeep
	}
}

func bitbucketCommentOf(raw any) (bitbucketComment, bool) {
	m, ok := raw.(*jq.Obj)
	if !ok || m == nil {
		return bitbucketComment{}, false
	}
	comment := bitbucketComment{
		path:  bitbucketPath(orderedString(m, fieldPath)),
		body:  orderedString(m, fieldBody),
		left:  strings.EqualFold(orderedString(m, "side"), bitbucketSideLeft),
		line:  orderedInt(m, fieldLine),
		start: orderedInt(m, fieldStartLine),
	}
	if comment.path == "" || comment.body == "" || comment.line <= 0 {
		return bitbucketComment{}, false
	}
	return comment, true
}

func bitbucketPath(path string) string {
	for _, prefix := range []string{"a/", "b/"} {
		if rest, ok := strings.CutPrefix(path, prefix); ok {
			return rest
		}
	}
	return path
}

func bitbucketNewSidePaths(dir string) (map[string]bool, error) {
	hs, err := hunks.Load(dir)
	if err != nil {
		return nil, jq.Sealed("read bitbucket hunk index", err)
	}
	paths := make(map[string]bool, len(hs))
	for _, h := range hs {
		if h.Side == hunkSideNew {
			paths[h.File] = true
		}
	}
	return paths, nil
}

func bitbucketAnchorWarnings(losses bitbucketLosses) []string {
	var warnings []string
	for _, loss := range []struct {
		message string
		n       int
	}{
		{message: msgBitbucketDropped, n: losses.dropped},
		{message: msgBitbucketDeleted, n: losses.deleted},
		{message: msgBitbucketMulti, n: losses.multi},
	} {
		if loss.n > 0 {
			warnings = append(warnings, fmt.Sprintf(loss.message, loss.n))
		}
	}
	return warnings
}
