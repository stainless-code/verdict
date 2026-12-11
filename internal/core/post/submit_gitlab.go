package postcore

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
)

const (
	toolGlab              = "glab"
	gitlabPositionText    = "text"
	gitlabDiscussionsPath = "/discussions"
	// 100 is the GitLab API maximum page size.
	gitlabPageQuery = "?per_page=100"
	gitlabSideLeft  = "LEFT"
	flagPaginate    = "--paginate"
	flagRawField    = "-f"
	approveSHAField = "sha="
	flagHeader      = "--header"
	// glab marks a body as JSON only for a `--field` request, so a `--input`
	// write without this header goes out with no content type and GitLab
	// refuses it with 415.
	gitlabContentType = "Content-Type: application/json"
)

var errGitLabMRShape = shapeError("gitlab merge request read unreadable")

type gitlabDiffRefs struct {
	BaseSHA  string `json:"base_sha"`
	HeadSHA  string `json:"head_sha"`
	StartSHA string `json:"start_sha"`
}

type gitlabMR struct {
	DiffRefs gitlabDiffRefs `json:"diff_refs"`
	WebURL   string         `json:"web_url"`
	SHA      string         `json:"sha"`
	IID      int            `json:"iid"`
}

func (mr *gitlabMR) headSHA() string {
	if mr.DiffRefs.HeadSHA != "" {
		return mr.DiffRefs.HeadSHA
	}
	return mr.SHA
}

func (mr *gitlabMR) diffRefsComplete() bool {
	return mr.DiffRefs.BaseSHA != "" && mr.DiffRefs.StartSHA != "" && mr.headSHA() != ""
}

type gitlabNoteReceipt struct {
	createdAt string
	id        int
}

type gitlabPostPayload struct {
	body     string
	event    string
	commitID string
	comments []gitlabPostComment
	dropped  int
	summary  bool
}

type gitlabPostComment struct {
	path  string
	body  string
	side  string
	line  int
	start int
}

type gitlabDiff struct {
	lines   map[int]gitlabDiffLine
	oldPath string
}

type gitlabDiffLine struct {
	old   int
	added bool
}

// GitLab accepts a URL-encoded repo path wherever a numeric project id goes.
func gitlabEndpoint(repo, pr, suffix string) string {
	return "projects/" + url.PathEscape(repo) + "/merge_requests/" + pr + suffix
}

func gitlabReadArgv(repo, pr, suffix string) []string {
	return []string{toolGlab, cmdAPI, gitlabEndpoint(repo, pr, suffix)}
}

func gitlabWriteArgv(repo, pr, suffix string) []string {
	return gitlabMethodWriteArgv(repo, pr, methodPost, suffix)
}

func gitlabMethodWriteArgv(repo, pr, method, suffix string) []string {
	return []string{
		toolGlab, cmdAPI, gitlabEndpoint(repo, pr, suffix),
		flagMethod, method, flagHeader, gitlabContentType, flagInput, "-",
	}
}

func gitlabMRRead(ctx context.Context, cmdr Commander, repo, pr string) (gitlabMR, core.Result, error) {
	res, err := runReadRetry(ctx, cmdr, &core.Command{Argv: gitlabReadArgv(repo, pr, "")})
	if err != nil {
		return gitlabMR{}, res, err
	}
	mr, ok := decodeGitLabMR(res.Stdout)
	if !ok {
		return gitlabMR{}, res, errGitLabMRShape
	}
	return mr, res, nil
}

func decodeGitLabMR(raw string) (gitlabMR, bool) {
	var mr gitlabMR
	if err := json.Unmarshal([]byte(raw), &mr); err != nil {
		return gitlabMR{}, false
	}
	return mr, true
}

func gitlabSelfLogin(ctx context.Context, cmdr Commander) (string, error) {
	if cmdr == nil {
		return "", errNoCommander
	}
	res, err := runReadRetry(ctx, cmdr, &core.Command{Argv: []string{toolGlab, cmdAPI, "user"}})
	if err != nil {
		return "", err
	}
	var user struct {
		Username string `json:"username"`
	}
	if uerr := json.Unmarshal([]byte(res.Stdout), &user); uerr != nil {
		return "", jq.Sealed("gitlab self login", uerr)
	}
	return user.Username, nil
}

func gitlabPost(ctx context.Context, cmdr Commander, caps core.HostCapabilities, repo, pr, dir, payload string) postAttempt {
	part, ok := parseGitLabPayload(payload)
	if !ok {
		return postFailure(dir, msgGitLabPayload, false, nil)
	}
	mr, res, err := gitlabMRRead(ctx, cmdr, repo, pr)
	if err != nil {
		return postFailure(dir, failureReason(res, err), false, nil)
	}
	warnings := gitlabPostWarnings(&part)
	if len(part.comments) > 0 && !mr.diffRefsComplete() {
		return postFailure(dir, msgGitLabNoDiffRefs, false, warnings)
	}
	posted, links, attempt, ok := gitlabDiscussions(ctx, cmdr, repo, pr, &mr, gitlabDiffIndex(dir), &part, dir, warnings)
	if !ok {
		return attempt
	}
	note, attempt, ok := gitlabSummaryNote(ctx, cmdr, repo, pr, &part, posted, dir, warnings)
	if !ok {
		return attempt
	}
	approved, attempt, ok := gitlabApproveLeg(ctx, cmdr, caps, repo, pr, &part, dir, warnings)
	if !ok {
		return attempt
	}
	resAttempt := postAccepted(dir, gitlabReceiptObject(&mr, note, approved), "", warnings)
	resAttempt.inlineLinks = links
	return resAttempt
}

func gitlabSummaryNote(
	ctx context.Context, cmdr Commander, repo, pr string, part *gitlabPostPayload,
	posted int, dir string, warnings []string,
) (gitlabNoteReceipt, postAttempt, bool) {
	if !part.summary {
		return gitlabNoteReceipt{}, postAttempt{}, true
	}
	res, err := gitlabCall(ctx, cmdr, gitlabWriteArgv(repo, pr, "/notes"), jq.NewObj(fieldBody, part.body).MarshalPretty())
	if err != nil || res.ExitCode != 0 {
		reason := failureReason(res, err)
		return gitlabNoteReceipt{}, postFailure(dir, reason, posted > 0,
			append(warnings, gitlabProgress(posted, len(part.comments))...)), false
	}
	return decodeGitLabNote(res.Stdout), postAttempt{}, true
}

func gitlabApproveLeg(
	ctx context.Context, cmdr Commander, caps core.HostCapabilities,
	repo, pr string, part *gitlabPostPayload, dir string, warnings []string,
) (bool, postAttempt, bool) {
	if part.event != eventApprove || !caps.Approve {
		return false, postAttempt{}, true
	}
	ares, err := gitlabApprove(ctx, cmdr, repo, pr, part.commitID)
	if err != nil || ares.ExitCode != 0 {
		return false, postFailure(dir, failureReason(ares, err), true, warnings), false
	}
	return true, postAttempt{}, true
}

func gitlabDiscussions(
	ctx context.Context, cmdr Commander, repo, pr string, mr *gitlabMR,
	diff map[string]gitlabDiff, part *gitlabPostPayload, dir string, warnings []string,
) (int, []summaryInlineLink, postAttempt, bool) {
	links := make([]summaryInlineLink, 0, len(part.comments))
	for k, c := range part.comments {
		body := jq.NewObj(fieldBody, c.body, "position", gitlabPosition(mr, diff[c.path], c)).MarshalPretty()
		res, err := gitlabCall(ctx, cmdr, gitlabWriteArgv(repo, pr, gitlabDiscussionsPath), body)
		if err != nil || res.ExitCode != 0 {
			reason := failureReason(res, err)
			return k, nil, postFailure(dir, reason, k > 0, append(warnings, gitlabProgress(k, len(part.comments))...)), false
		}
		links = append(links, gitlabDiscussionInlineLink(mr.WebURL, c, res.Stdout))
	}
	return len(part.comments), links, postAttempt{}, true
}

func gitlabDiscussionInlineLink(mrURL string, c gitlabPostComment, raw string) summaryInlineLink {
	link := summaryInlineLink{Path: c.path, Line: c.line, Body: c.body}
	var resp struct {
		Notes []struct {
			WebURL string `json:"web_url"`
			ID     int    `json:"id"`
		} `json:"notes"`
	}
	if err := json.Unmarshal([]byte(raw), &resp); err == nil && len(resp.Notes) > 0 {
		switch {
		case resp.Notes[0].WebURL != "":
			link.URL = resp.Notes[0].WebURL
		case mrURL != "" && resp.Notes[0].ID > 0:
			link.URL = mrURL + "#note_" + strconv.Itoa(resp.Notes[0].ID)
		}
	}
	return link
}

func gitlabApprove(ctx context.Context, cmdr Commander, repo, pr, sha string) (core.Result, error) {
	argv := []string{toolGlab, cmdAPI, gitlabEndpoint(repo, pr, "/approve"), flagMethod, methodPost}
	if sha != "" {
		argv = append(argv, flagRawField, approveSHAField+sha)
	}
	return gitlabCall(ctx, cmdr, argv, "")
}

func gitlabCall(ctx context.Context, cmdr Commander, argv []string, body string) (core.Result, error) {
	cmd := &core.Command{Argv: argv}
	if body != "" {
		cmd.Stdin = strings.NewReader(body)
	}
	res, err := cmdr.Run(ctx, cmd)
	if err != nil {
		return res, jq.Sealed("gitlab call", err)
	}
	return res, nil
}

func gitlabPosition(mr *gitlabMR, file gitlabDiff, c gitlabPostComment) *jq.Obj {
	oldPath := file.oldPath
	if oldPath == "" {
		oldPath = c.path
	}
	pos := jq.NewObj(
		"position_type", gitlabPositionText,
		"base_sha", mr.DiffRefs.BaseSHA,
		"start_sha", mr.DiffRefs.StartSHA,
		"head_sha", mr.headSHA(),
		"old_path", oldPath,
		"new_path", c.path,
	)
	if strings.EqualFold(c.side, gitlabSideLeft) {
		pos.Set("old_line", c.line)
		return pos
	}
	pos.Set("new_line", c.line)
	if line, ok := file.lines[c.line]; ok && !line.added && line.old > 0 {
		pos.Set("old_line", line.old)
	}
	return pos
}

func gitlabDiffIndex(dir string) map[string]gitlabDiff {
	raw, err := noblock.ReadFile(dir + "/full.diff")
	if err != nil {
		return nil
	}
	text := string(raw)
	files := hunks.Files(text)
	lines := strings.Split(text, newline)
	out := make(map[string]gitlabDiff, len(files))
	for i := range files {
		out[files[i].Path] = gitlabDiff{
			oldPath: files[i].OldPath,
			lines:   gitlabLineMap(lines, files[i].StartLine, files[i].EndLine),
		}
	}
	return out
}

func gitlabLineMap(lines []string, start, end int) map[int]gitlabDiffLine {
	out := map[int]gitlabDiffLine{}
	old, cur, body := 0, 0, false
	for i := start; i < end && i < len(lines); i++ {
		ln := lines[i]
		if strings.HasPrefix(ln, "@@ -") {
			old, cur, body = hunkNumbers(ln)
			continue
		}
		if !body {
			continue
		}
		old, cur = recordLine(out, ln, old, cur)
	}
	return out
}

const hunkHeaderFields = 3

func hunkNumbers(header string) (old, cur int, ok bool) {
	fields := strings.Fields(header)
	if len(fields) < hunkHeaderFields || !strings.HasPrefix(fields[1], "-") || !strings.HasPrefix(fields[2], "+") {
		return 0, 0, false
	}
	return rangeStart(fields[1]), rangeStart(fields[2]), true
}

func rangeStart(field string) int {
	head, _, _ := strings.Cut(strings.TrimLeft(field, "-+"), ",")
	n, err := strconv.Atoi(head)
	if err != nil {
		return 0
	}
	return n
}

func parseGitLabPayload(payload string) (gitlabPostPayload, bool) {
	doc, err := jq.DecodeOrdered([]byte(payload))
	if err != nil {
		return gitlabPostPayload{}, false
	}
	obj, ok := doc.(*jq.Obj)
	if !ok || obj == nil {
		return gitlabPostPayload{}, false
	}
	comments, _ := obj.Get(fieldComments)
	_, hasSummary := obj.Get(fieldBody)
	out := gitlabPostPayload{
		summary:  hasSummary,
		body:     orderedString(obj, fieldBody),
		event:    orderedString(obj, "event"),
		commitID: orderedString(obj, "commit_id"),
	}
	for _, c := range jq.Elements(comments) {
		comment, ok := gitlabComment(c)
		if !ok {
			out.dropped++
			continue
		}
		out.comments = append(out.comments, comment)
	}
	return out, true
}

func gitlabComment(c any) (gitlabPostComment, bool) {
	m, ok := c.(*jq.Obj)
	if !ok || m == nil {
		return gitlabPostComment{}, false
	}
	comment := gitlabPostComment{
		path:  orderedString(m, fieldPath),
		body:  orderedString(m, fieldBody),
		side:  orderedString(m, "side"),
		line:  orderedInt(m, fieldLine),
		start: orderedInt(m, fieldStartLine),
	}
	if comment.path == "" || comment.body == "" || comment.line <= 0 {
		return gitlabPostComment{}, false
	}
	return comment, true
}

func orderedInt(obj *jq.Obj, key string) int {
	v, ok := obj.Get(key)
	if !ok {
		return 0
	}
	n, _ := jq.IntOf(v)
	return n
}

func gitlabPostWarnings(part *gitlabPostPayload) []string {
	var warnings []string
	if n := countGitLabMultiLine(part.comments); n > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"gitlab positions are single-line — %d multi-line anchor(s) anchored at their end line", n))
	}
	if part.dropped > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"gitlab inline discussions need a path, line, and body — %d finding(s) kept out of the diff", part.dropped))
	}
	return warnings
}

func countGitLabMultiLine(comments []gitlabPostComment) int {
	n := 0
	for _, c := range comments {
		if c.start > 0 && c.start != c.line {
			n++
		}
	}
	return n
}

func gitlabProgress(landed, total int) []string {
	if landed == 0 {
		return nil
	}
	return []string{fmt.Sprintf(
		"gitlab post stopped after %d of %d inline discussion(s) — a re-run reposts them", landed, total)}
}

func gitlabReceiptObject(mr *gitlabMR, note gitlabNoteReceipt, approved bool) string {
	state := "commented"
	if approved {
		state = "approved"
	}
	id := note.id
	if id == 0 {
		id = mr.IID
	}
	obj := jq.NewObj(
		"id", id,
		"state", state,
		"html_url", mr.WebURL,
		"submitted_at", note.createdAt,
	)
	return strings.TrimRight(jq.PrettyOrdered(obj), newline)
}

func decodeGitLabNote(raw string) gitlabNoteReceipt {
	var note struct {
		CreatedAt string `json:"created_at"`
		ID        int    `json:"id"`
	}
	if err := json.Unmarshal([]byte(raw), &note); err != nil {
		return gitlabNoteReceipt{}
	}
	return gitlabNoteReceipt{id: note.ID, createdAt: note.CreatedAt}
}

// git renders a blank context line as an empty string with no leading space.
func recordLine(out map[int]gitlabDiffLine, ln string, old, cur int) (int, int) {
	switch {
	case strings.HasPrefix(ln, `\`):
		return old, cur
	case strings.HasPrefix(ln, "+"):
		out[cur] = gitlabDiffLine{added: true}
		return old, cur + 1
	case strings.HasPrefix(ln, "-"):
		return old + 1, cur
	default:
		out[cur] = gitlabDiffLine{old: old}
		return old + 1, cur + 1
	}
}
