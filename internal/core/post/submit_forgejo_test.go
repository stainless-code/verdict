package postcore

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/forgejo"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	forgejoHead = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	forgejoAPI  = "https://forgejo.invalid/api/v1/repos/acme/app/pulls/7"

	forgejoReadPrefix    = "curl\x00--config\x00-\x00-sf\x00"
	forgejoPullRoute     = forgejoReadPrefix + forgejoAPI
	forgejoUserRoute     = forgejoReadPrefix + "https://forgejo.invalid/api/v1/user"
	forgejoReviewsRoute  = forgejoReadPrefix + "-i\x00" + forgejoAPI + "/reviews?limit=50&page=1"
	forgejoCommentsRoute = forgejoReadPrefix + forgejoAPI + "/reviews/301/comments"
	forgejoWriteRoute    = "curl\x00--config\x00" + configPlaceholder + "\x00-sS\x00-i\x00" +
		"-H\x00Content-Type: application/json\x00-X\x00POST\x00--data-binary\x00@-\x00" + forgejoAPI + "/reviews"
)

const forgejoTestDiff = "diff --git a/notes.txt b/notes.txt\n--- a/notes.txt\n+++ b/notes.txt\n@@ -1,3 +1,3 @@\n" +
	" top\n-old line\n+new line\n bottom\n" +
	"diff --git a/gone.txt b/gone.txt\ndeleted file mode 100644\n--- a/gone.txt\n+++ /dev/null\n@@ -1,2 +0,0 @@\n-a\n-b\n"

func forgejoEnv() map[string]string {
	return map[string]string{"FORGEJO_HOST": "https://forgejo.invalid", "FORGEJO_TOKEN": "eval-token"}
}

func forgejoPostDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"PR.json":   `{"provider":"forgejo","number":7,"state":"open","head_sha":"` + forgejoHead + `","author":"mate"}`,
		"full.diff": forgejoTestDiff,
		"hunks.tsv": "gone.txt\tOLD\t1\t2\nnotes.txt\tOLD\t1\t3\nnotes.txt\tNEW\t1\t3\n",
	}
	for name, body := range files {
		if err := writeTestFile(dir+"/"+name, body); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func forgejoPayload(event, comments string) string {
	return `{"body":"> ✅ Looks good","event":"` + event + `","commit_id":"` + forgejoHead + `","comments":[` + comments + `]}`
}

func forgejoAnswer(status, body string) string {
	return "HTTP/1.1 " + status + "\r\nContent-Type: application/json\r\n\r\n" + body + "\n"
}

func forgejoReviewBody(state string) string {
	return `{"id":901,"state":"` + state + `","commit_id":"` + forgejoHead + `",` +
		`"submitted_at":"2026-11-02T12:00:00Z","html_url":"https://forgejo.invalid/acme/app/pulls/7#issuecomment-901"}`
}

func forgejoCommander(t *testing.T, write string) *scriptCommander {
	t.Helper()
	return &scriptCommander{t: t, out: map[string]scriptResult{
		forgejoPullRoute:    {stdout: `{"head":{"sha":"` + forgejoHead + `"}}`},
		forgejoUserRoute:    {stdout: `{"login":"rev"}`},
		forgejoReviewsRoute: forgejoReviewList(0, `[]`),
		forgejoWriteRoute:   {stdout: write},
	}}
}

func forgejoPost(t *testing.T, cmdr Commander, dir, payload string) postAttempt {
	t.Helper()
	return forgejoHost{}.post(context.Background(), cmdr, forgejoEnv(),
		core.CapabilitiesFor(providerForgejo), "acme/app", "7", dir, payload)
}

func postedBodyDoc(t *testing.T, cmdr *scriptCommander, route string) map[string]any {
	t.Helper()
	for i, call := range cmdr.calls {
		if routeKey(call) != route {
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(cmdr.stdin[i]), &doc); err != nil {
			t.Fatalf("write stdin is not one JSON object: %v\n%s", err, cmdr.stdin[i])
		}
		return doc
	}
	t.Fatalf("no write call fired: %q", callKeys(cmdr))
	return nil
}

// Forgejo turns an event it does not know into a PENDING draft with a 200.
func TestForgejoEventMap(t *testing.T) {
	t.Parallel()
	tests := []struct {
		verdict string
		want    string
	}{
		{verdict: eventApprove, want: "APPROVED"},
		{verdict: eventRequestChanges, want: "REQUEST_CHANGES"},
		{verdict: eventComment, want: "COMMENT"},
		{verdict: "APPROVAL", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.verdict, func(t *testing.T) {
			t.Parallel()
			if got := forgejoEvent(tc.verdict); got != tc.want {
				t.Errorf("forgejoEvent(%q) = %q, want %q", tc.verdict, got, tc.want)
			}
		})
	}
}

func TestForgejoWriteRequest(t *testing.T) {
	t.Parallel()
	dir := forgejoPostDir(t)
	cmdr := forgejoCommander(t, forgejoAnswer("200 OK", forgejoReviewBody("REQUEST_CHANGES")))
	comment := `{"path":"notes.txt","body":"right side","line":2,"start_line":1,"side":"RIGHT"},` +
		`{"path":"b/notes.txt","body":"old side","line":2,"side":"LEFT"},` +
		`{"path":"notes.txt","body":"no line","line":"abc","side":"RIGHT"},` +
		`{"path":"gone.txt","body":"deleted","line":1,"side":"LEFT"}`
	attempt := forgejoPost(t, cmdr, dir, forgejoPayload(eventRequestChanges, comment))
	if !attempt.ok {
		t.Fatalf("post refused: %s", attempt.message)
	}
	body := postedBodyDoc(t, cmdr, forgejoWriteRoute)
	if got := body["event"]; got != "REQUEST_CHANGES" {
		t.Errorf("wire event = %v, want REQUEST_CHANGES", got)
	}
	if got := body["commit_id"]; got != forgejoHead {
		t.Errorf("wire commit_id = %v, want the reviewed head", got)
	}
	comments := jq.Elements(body["comments"])
	if len(comments) != 2 {
		t.Fatalf("wire comments = %v, want the two placeable findings", body["comments"])
	}
	assertForgejoWireAnchors(t, commentMap(t, comments[0]), commentMap(t, comments[1]))
	want := []string{
		"forgejo anchors need a numeric line — 1 finding(s) withheld from the review",
		"forgejo cannot anchor a comment on a file the change deletes — 1 finding(s) withheld at submit",
		"forgejo anchors are single-line — 1 multi-line anchor(s) anchored at their end line",
	}
	if strings.Join(attempt.warnings, "\n") != strings.Join(want, "\n") {
		t.Errorf("warnings = %q, want %q", attempt.warnings, want)
	}
}

func assertForgejoWireAnchors(t *testing.T, right, left map[string]any) {
	t.Helper()
	if right["path"] != "notes.txt" || right["new_position"] != float64(2) {
		t.Errorf("right anchor = %v, want notes.txt new_position 2", right)
	}
	assertForgejoAbsent(t, right, "old_position", "extra_lines_count", "start_line")
	if left["path"] != "notes.txt" || left["old_position"] != float64(2) {
		t.Errorf("left anchor = %v, want the b/ prefix stripped and old_position 2", left)
	}
	assertForgejoAbsent(t, left, "new_position")
}

// Forgejo reads new_position/old_position as file lines, and a range field
// would silently change the anchor.
func assertForgejoAbsent(t *testing.T, comment map[string]any, fields ...string) {
	t.Helper()
	for _, field := range fields {
		if _, has := comment[field]; has {
			t.Errorf("anchor carries %s: %v", field, comment)
		}
	}
}

func commentMap(t *testing.T, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("comment is not an object: %v", v)
	}
	return m
}

func TestForgejoApprovalEvent(t *testing.T) {
	t.Parallel()
	dir := forgejoPostDir(t)
	cmdr := forgejoCommander(t, forgejoAnswer("200 OK", forgejoReviewBody("APPROVED")))
	attempt := forgejoPost(t, cmdr, dir, forgejoPayload(eventApprove, `{"path":"notes.txt","body":"ok","line":2,"side":"RIGHT"}`))
	if !attempt.ok {
		t.Fatalf("approve refused: %s", attempt.message)
	}
	if got := postedBodyDoc(t, cmdr, forgejoWriteRoute)["event"]; got != "APPROVED" {
		t.Errorf("wire event = %v, want APPROVED", got)
	}
	var recorded map[string]any
	if err := json.Unmarshal([]byte(attempt.posted), &recorded); err != nil {
		t.Fatalf("receipt is not one JSON object: %v\n%s", err, attempt.posted)
	}
	if recorded["state"] != "APPROVED" || recorded["id"] != float64(901) {
		t.Errorf("receipt = %v, want state APPROVED and id 901", recorded)
	}
}

func TestForgejoPendingAnswerRefuses(t *testing.T) {
	t.Parallel()
	dir := forgejoPostDir(t)
	cmdr := forgejoCommander(t, forgejoAnswer("200 OK", forgejoReviewBody("PENDING")))
	attempt := forgejoPost(t, cmdr, dir, forgejoPayload(eventComment, ""))
	if attempt.ok {
		t.Fatal("a PENDING answer was accepted as a posted review")
	}
	want := "post failed: forgejo answered state PENDING, not the requested COMMENT"
	if !strings.Contains(attempt.message, want) {
		t.Errorf("refusal = %q, want %q", attempt.message, want)
	}
	if attempt.posted != "" {
		t.Errorf("a refused attempt carries a receipt: %q", attempt.posted)
	}
}

func TestForgejoNoCommitRefuses(t *testing.T) {
	t.Parallel()
	dir := forgejoPostDir(t)
	cmdr := forgejoCommander(t, forgejoAnswer("200 OK", forgejoReviewBody("COMMENT")))
	payload := `{"body":"x","event":"COMMENT","commit_id":null,"comments":[]}`
	attempt := forgejoPost(t, cmdr, dir, payload)
	if !strings.Contains(attempt.message, "carries no commit_id") {
		t.Fatalf("refusal = %q, want the missing commit_id", attempt.message)
	}
	if n := countCalls(cmdr, forgejoWriteRoute); n != 0 {
		t.Errorf("write calls = %d, want none before the commit guard", n)
	}
}

func TestForgejoDraftGateRefusesSelfDraft(t *testing.T) {
	t.Parallel()
	dir := forgejoPostDir(t)
	cmdr := forgejoCommander(t, forgejoAnswer("200 OK", forgejoReviewBody("COMMENT")))
	cmdr.out[forgejoReviewsRoute] = forgejoReviewList(1, `[{"id":301,"state":"PENDING","user":{"login":"rev"}}]`)
	attempt := forgejoPost(t, cmdr, dir, forgejoPayload(eventComment, ""))
	if !strings.Contains(attempt.message, "an unsubmitted review draft exists on this PR") ||
		!strings.Contains(attempt.message, "submit or discard") {
		t.Fatalf("refusal = %q, want the submit-or-discard hint", attempt.message)
	}
	if n := countCalls(cmdr, forgejoWriteRoute); n != 0 {
		t.Errorf("write calls = %d, want none while a draft exists", n)
	}
}

func TestForgejoDraftGateAllowsStrangerDraft(t *testing.T) {
	t.Parallel()
	dir := forgejoPostDir(t)
	cmdr := forgejoCommander(t, forgejoAnswer("200 OK", forgejoReviewBody("COMMENT")))
	cmdr.out[forgejoReviewsRoute] = forgejoReviewList(1, `[{"id":301,"state":"PENDING","user":{"login":"mate"}}]`)
	attempt := forgejoPost(t, cmdr, dir, forgejoPayload(eventComment, ""))
	if !attempt.ok {
		t.Fatalf("post refused on another user's draft: %s", attempt.message)
	}
	if n := countCalls(cmdr, forgejoWriteRoute); n != 1 {
		t.Errorf("write calls = %d, want the one review", n)
	}
}

func TestForgejoDraftGateUnreadableUserRefuses(t *testing.T) {
	t.Parallel()
	dir := forgejoPostDir(t)
	cmdr := forgejoCommander(t, forgejoAnswer("200 OK", forgejoReviewBody("COMMENT")))
	cmdr.out[forgejoUserRoute] = scriptResult{stdout: "not json"}
	attempt := forgejoPost(t, cmdr, dir, forgejoPayload(eventComment, ""))
	if !strings.Contains(attempt.message, "could not name the token user") {
		t.Fatalf("refusal = %q, want the unreadable user read named", attempt.message)
	}
	if n := countCalls(cmdr, forgejoWriteRoute); n != 0 {
		t.Errorf("write calls = %d, want none before the draft gate completes", n)
	}
}

func TestParseForgejoResponse(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		raw    string
		body   string
		status int
		ok     bool
	}{
		{
			name:   "crlf",
			raw:    "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n\r\n{\"id\":901}",
			status: 200, body: `{"id":901}`, ok: true,
		},
		{
			name:   "lf",
			raw:    "HTTP/2 422 Unprocessable Entity\nContent-Type: application/json\n\n{\"message\":\"approve your own pull is not allowed\"}",
			status: 422, body: `{"message":"approve your own pull is not allowed"}`, ok: true,
		},
		{name: "headers only", raw: "HTTP/1.1 204 No Content\r\n\r\n", status: 204, ok: true},
		{name: "no status line", raw: "curl: (6) Could not resolve host", ok: false},
		{name: "empty", raw: "", ok: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertForgejoResponse(t, tc.raw, tc.status, tc.body, tc.ok)
		})
	}
}

func assertForgejoResponse(t *testing.T, raw string, status int, body string, ok bool) {
	t.Helper()
	got, parsed := parseForgejoResponse(raw)
	if parsed != ok {
		t.Fatalf("parse ok = %v, want %v (%+v)", parsed, ok, got)
	}
	if !parsed {
		return
	}
	if got.status != status || got.body != body {
		t.Errorf("parse = %+v, want status %d body %q", got, status, body)
	}
}

func forgejoState(t *testing.T, dir string, cmdr Commander) *state {
	t.Helper()
	return &state{
		req: &Request{
			Runtime: &core.Runtime{Env: forgejoEnv(), Commander: cmdr, Now: func() time.Time { return postTestTime }},
			Repo:    "acme/app", Pr: "7", Effective: core.Defaults(),
		},
		dir: dir,
	}
}

func TestForgejoNon200QuotesHostAndNeverRetries(t *testing.T) {
	t.Parallel()
	dir := forgejoPostDir(t)
	cmdr := forgejoCommander(t, forgejoAnswer("422 Unprocessable Entity",
		`{"message":"approve your own pull is not allowed"}`))
	st := forgejoState(t, dir, cmdr)
	posted, ref := st.postOneWithRetry(context.Background(), cmdr, forgejoPayload(eventComment, ""))
	if posted != "" || ref == nil {
		t.Fatalf("posted = %q, refusal = %v; want a refusal", posted, ref)
	}
	if ref.Code != codePostFailed {
		t.Errorf("refusal code = %q, want post-failed", ref.Code)
	}
	if !strings.Contains(ref.Message, "approve your own pull is not allowed") {
		t.Errorf("refusal = %q, want the host's own message", ref.Message)
	}
	if n := countCalls(cmdr, forgejoWriteRoute); n != 1 {
		t.Errorf("write calls = %d, want exactly 1 (a partial write is never replayed)", n)
	}
}

func TestForgejoReads(t *testing.T) {
	t.Parallel()
	dir := forgejoPostDir(t)
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		forgejoPullRoute:     {stdout: `{"head":{"sha":"` + forgejoHead + `"}}`},
		forgejoUserRoute:     {stdout: `{"login":"rev"}`},
		forgejoReviewsRoute:  forgejoReviewList(2, `[{"id":301,"state":"COMMENT"},{"id":302,"state":"PENDING"}]`),
		forgejoCommentsRoute: {stdout: `[{"id":401},{"id":402,"resolver":{"login":"rev"}}]`},
	}}
	host := forgejoHost{}
	sha, err := host.liveSHA(context.Background(), cmdr, forgejoEnv(), "acme/app", "7")
	if err != nil || sha != forgejoHead {
		t.Errorf("liveSHA = %q, %v; want the fixture head", sha, err)
	}
	me, err := host.selfLogin(context.Background(), cmdr, forgejoEnv())
	if err != nil || me.Login != "rev" {
		t.Errorf("selfLogin = %+v, %v; want rev", me, err)
	}
	assertForgejoRecheck(t, cmdr, dir)
	wantConfig := "header = \"Authorization: token eval-token\"\n"
	for i, call := range cmdr.calls {
		assertForgejoNoCredential(t, call, "eval-token", "Authorization")
		if cmdr.stdin[i] != wantConfig {
			t.Errorf("call %d config = %q, want %q", i, cmdr.stdin[i], wantConfig)
		}
	}
}

func assertForgejoRecheck(t *testing.T, cmdr *scriptCommander, dir string) {
	t.Helper()
	open, reason, err := recheckThreads(context.Background(), cmdr, forgejoEnv(), providerForgejo, "acme/app", "7", dir)
	if err != nil || reason != "" {
		t.Fatalf("recheck = %d, %q, %v", open, reason, err)
	}
	if open != 1 {
		t.Errorf("open threads = %d, want the one unresolved comment", open)
	}
	for _, call := range cmdr.calls {
		if strings.Contains(strings.Join(call, " "), "reviews/302/comments") {
			t.Errorf("recheck read a pending review's comments: %q", call)
		}
	}
}

func TestForgejoHostSeam(t *testing.T) {
	t.Parallel()
	writer, reader, _ := hostFor(providerForgejo)
	if got := writer.tool(); got != "curl" {
		t.Errorf("forgejo tool = %q, want curl", got)
	}
	if ref := reader.auth(forgejoEnv()); ref != nil {
		t.Errorf("auth refused a complete environment: %v", ref)
	}
	ref := reader.auth(map[string]string{})
	if ref == nil || ref.Code != "auth-missing" {
		t.Fatalf("auth = %v, want auth-missing", ref)
	}
	if want := "forgejo needs FORGEJO_HOST=https://host and FORGEJO_TOKEN set"; ref.Message != want {
		t.Errorf("auth message = %q, want %q", ref.Message, want)
	}
}

func TestForgejoFlattenCountIsLiteral(t *testing.T) {
	t.Parallel()
	dir := forgejoPostDir(t)
	part, ok := parseForgejoPayload(dir, forgejoPayload(eventComment,
		`{"path":"notes.txt","body":"a","line":2,"start_line":1,"side":"RIGHT"},`+
			`{"path":"notes.txt","body":"b","line":3,"start_line":1,"side":"RIGHT"}`))
	if !ok {
		t.Fatal("payload unreadable")
	}
	want := "forgejo anchors are single-line — 2 multi-line anchor(s) anchored at their end line"
	if len(part.warnings) != 1 || part.warnings[0] != want {
		t.Errorf("warnings = %q, want %q", part.warnings, want)
	}
	if len(part.comments) != 2 || part.comments[1].line != 3 {
		t.Errorf("comments = %+v, want both anchored at their end line", part.comments)
	}
}

type credentialFileCommander struct {
	*scriptCommander
	path string
	mode os.FileMode
}

func (c *credentialFileCommander) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if path := configPathOf(cmd.Argv); path != "" {
		c.path = path
		if info, err := os.Stat(path); err == nil {
			c.mode = info.Mode().Perm()
		}
	}
	return c.scriptCommander.Run(ctx, cmd)
}

func configPathOf(argv []string) string {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "--config" && argv[i+1] != "-" {
			return argv[i+1]
		}
	}
	return ""
}

func TestForgejoWriteCredentialFileOwnerOnlyAndCleaned(t *testing.T) {
	t.Parallel()
	dir := forgejoPostDir(t)
	base := forgejoCommander(t, forgejoAnswer("200 OK", forgejoReviewBody("COMMENT")))
	cmdr := &credentialFileCommander{scriptCommander: base}
	attempt := forgejoPost(t, cmdr, dir, forgejoPayload(eventComment, ""))
	if !attempt.ok {
		t.Fatalf("post refused: %s", attempt.message)
	}
	i := callIndex(base, forgejoWriteRoute)
	if i < 0 {
		t.Fatalf("no write call: %q", callKeys(base))
	}
	assertForgejoNoCredential(t, base.calls[i], "eval-token", "Authorization")
	if want := "header = \"Authorization: token eval-token\"\n"; base.configs[i] != want {
		t.Errorf("config = %q, want %q", base.configs[i], want)
	}
	if runtime.GOOS != "windows" && cmdr.mode != 0o600 {
		t.Errorf("config mode = %04o, want 0600", cmdr.mode)
	}
	if _, err := os.Stat(cmdr.path); !os.IsNotExist(err) {
		t.Errorf("credential file survived the write: %v", err)
	}
}

func TestForgejoWriteCredentialFileCleanedOnFailure(t *testing.T) {
	t.Parallel()
	dir := forgejoPostDir(t)
	base := forgejoCommander(t, "")
	base.out[forgejoWriteRoute] = scriptResult{stderr: "curl: (7) could not connect", fail: true}
	cmdr := &credentialFileCommander{scriptCommander: base}
	attempt := forgejoPost(t, cmdr, dir, forgejoPayload(eventComment, ""))
	if attempt.ok {
		t.Fatal("a failed write was accepted")
	}
	if cmdr.path == "" {
		t.Fatal("no credential file was staged")
	}
	if _, err := os.Stat(cmdr.path); !os.IsNotExist(err) {
		t.Errorf("credential file survived the failure: %v", err)
	}
}

func TestForgejoReadRetryReplaysConfig(t *testing.T) {
	t.Parallel()
	cmdr := &forgejoRetryCommander{t: t}
	auth, _, ref := forgejo.APIBase(forgejoEnv())
	if ref != nil {
		t.Fatalf("auth: %s: %s", ref.Code, ref.Message)
	}
	login, rerr := forgejoSelfLogin(context.Background(), cmdr, auth, "https://forgejo.invalid/api/v1/user")
	if rerr != nil || login != "rev" {
		t.Fatalf("selfLogin = %q, %v; want rev", login, rerr)
	}
	want := "header = \"Authorization: token eval-token\"\n"
	if len(cmdr.stdin) != 2 || cmdr.stdin[0] != want || cmdr.stdin[1] != want {
		t.Errorf("config per attempt = %q, want two %q", cmdr.stdin, want)
	}
}

type forgejoRetryCommander struct {
	t     *testing.T
	stdin []string
}

func (c *forgejoRetryCommander) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	c.t.Helper()
	var raw string
	if cmd.Stdin != nil {
		b, err := io.ReadAll(cmd.Stdin)
		if err != nil {
			c.t.Fatal(err)
		}
		raw = string(b)
	}
	c.stdin = append(c.stdin, raw)
	if len(c.stdin) == 1 {
		return core.Result{ExitCode: 1, Stderr: "HTTP 429: secondary rate limit exceeded, retry-after: 0"}, nil
	}
	return core.Result{Stdout: `{"login":"rev"}`}, nil
}

func (*forgejoRetryCommander) LookPath(string) error { return nil }

func callIndex(cmdr *scriptCommander, key string) int {
	for i, call := range cmdr.calls {
		if routeKey(call) == key {
			return i
		}
	}
	return -1
}

func assertForgejoNoCredential(t *testing.T, argv []string, secrets ...string) {
	t.Helper()
	joined := strings.Join(argv, " ")
	for _, secret := range secrets {
		if strings.Contains(joined, secret) {
			t.Errorf("argv carries %q: %q", secret, argv)
		}
	}
}
