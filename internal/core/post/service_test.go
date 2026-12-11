package postcore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/sig"
	"github.com/stainless-code/verdict/internal/testenv"
)

type scriptCommander struct {
	out     map[string]scriptResult
	t       *testing.T
	calls   [][]string
	stdin   []string
	configs []string
	bodies  []string
}

type scriptResult struct {
	stdout string
	stderr string
	fail   bool
}

const (
	configPlaceholder = "CONFIG"
	bodyPlaceholder   = "BODY"
)

func routeKey(argv []string) string {
	out := append([]string{}, argv...)
	for i := 0; i+1 < len(out); i++ {
		switch {
		case out[i] == "--config" && out[i+1] != "-":
			out[i+1] = configPlaceholder
		case out[i] == "--body" && strings.HasPrefix(out[i+1], "@") && out[i+1] != "@-":
			out[i+1] = "@" + bodyPlaceholder
		}
	}
	return strings.Join(out, "\x00")
}

func (s *scriptCommander) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	s.t.Helper()
	s.calls = append(s.calls, append([]string{}, cmd.Argv...))
	var stdin string
	if cmd.Stdin != nil {
		raw, rerr := io.ReadAll(cmd.Stdin)
		if rerr == nil {
			stdin = string(raw)
		}
	}
	s.stdin = append(s.stdin, stdin)
	s.configs = append(s.configs, s.readConfig(cmd.Argv))
	s.bodies = append(s.bodies, s.readBody(cmd.Argv))
	key := routeKey(cmd.Argv)
	res, ok := s.result(key)
	if !ok {
		s.t.Errorf("unexpected argv: %q", cmd.Argv)
		return core.Result{}, errors.New("unexpected argv")
	}
	out := core.Result{Stdout: res.stdout, Stderr: res.stderr}
	if res.fail {
		out.ExitCode = 1
	}
	return out, nil
}

func (s *scriptCommander) readConfig(argv []string) string {
	s.t.Helper()
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] != "--config" || argv[i+1] == "-" {
			continue
		}
		raw, err := os.ReadFile(argv[i+1])
		if err != nil {
			s.t.Errorf("read curl config: %v", err)
			return ""
		}
		return string(raw)
	}
	return ""
}

func (s *scriptCommander) readBody(argv []string) string {
	s.t.Helper()
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] != "--body" || !strings.HasPrefix(argv[i+1], "@") {
			continue
		}
		raw, err := os.ReadFile(strings.TrimPrefix(argv[i+1], "@"))
		if err != nil {
			s.t.Errorf("read request body: %v", err)
			return ""
		}
		return string(raw)
	}
	return ""
}

func (s *scriptCommander) LookPath(string) error { return nil }

type testProgress struct {
	warnings *[]string
	human    *[]string
}

func (p testProgress) Human(line string) {
	if p.human != nil {
		*p.human = append(*p.human, line)
	}
}

func (p testProgress) Warn(msg string) { *p.warnings = append(*p.warnings, msg) }

func (p testProgress) Diag(string) {}

var postTestTime = time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)

func postTestReq(cmdr Commander, flags Flags, warnings *[]string, human *[]string) *Request {
	root := ""
	return &Request{
		Runtime: &core.Runtime{
			Env:       map[string]string{},
			Now:       func() time.Time { return postTestTime },
			Progress:  testProgress{warnings: warnings, human: human},
			Commander: cmdr,
		},
		Repo:      "acme/app",
		Pr:        "7",
		Root:      &root,
		Flags:     flags,
		Effective: core.Defaults(),
		JSONMode:  true,
		Warnings:  []string{},
	}
}

func writeTestFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(testenv.MaybeFindingsReview(path, content)), 0o644)
}

func postTestState(dir, commitID string, flags Flags, warnings *[]string) *state {
	root := ""
	req := &Request{
		Runtime: &core.Runtime{
			Env:      map[string]string{},
			Now:      func() time.Time { return postTestTime },
			Progress: testProgress{warnings: warnings},
		},
		Repo:      "acme/app",
		Pr:        "7",
		Root:      &root,
		Flags:     flags,
		Effective: core.Defaults(),
	}
	return &state{req: req, warnings: *warnings, dir: dir, commitID: commitID, flags: flags}
}

func refusalCode(err error) (string, bool) {
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		return ref.Code, true
	}
	return "", false
}

func TestFinalizerGuard(t *testing.T) {
	t.Parallel()
	const head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tests := []finalizerCase{
		{"missing-proceeds", "", head, "", "", ""},
		{"garbage-proceeds", "not json{{{", head, "", "unreadable", ""},
		{"headless-proceeds", "{}", head, "", "carries no head", ""},
		{"null-proceeds", "null", head, "", "carries no head", ""},
		{"different-sha-proceeds", `{"head":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`, head, "", "", ""},
		{"same-sha-refuses", `{"head":"` + head + `","posted_at":"2026-01-01T00:00:00Z"}`, head, "already-posted", "", "--base-sha aaaaaaa"},
		{"empty-commit-proceeds", `{"head":"` + head + `"}`, "", "", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkFinalizerCase(t, &tc)
		})
	}
	forceCase := finalizerCase{"force-overrides", `{"head":"` + head + `"}`, head, "", "", ""}
	dir := t.TempDir()
	if err := writeTestFile(dir+"/post.json", forceCase.postJSON); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	p := postTestState(dir, forceCase.commitID, Flags{Force: true}, &warnings)
	if ref := p.finalizerGuard(); ref != nil {
		t.Errorf("forced repost refused: %v", ref)
	}
}

type finalizerCase struct {
	name      string
	postJSON  string
	commitID  string
	wantCode  string
	wantWarn  string
	wantPiece string
}

//nolint:revive,cyclop // table legs assert code, message, and warnings inline
func checkFinalizerCase(t *testing.T, tc *finalizerCase) {
	t.Helper()
	dir := t.TempDir()
	if tc.postJSON != "" {
		if err := writeTestFile(dir+"/post.json", tc.postJSON); err != nil {
			t.Fatal(err)
		}
	}
	var warnings []string
	p := postTestState(dir, tc.commitID, Flags{}, &warnings)
	ref := p.finalizerGuard()
	if tc.wantWarn != "" {
		joined := strings.Join(p.warnings, "\n")
		if !strings.Contains(joined, tc.wantWarn) {
			t.Errorf("warnings miss %q: %q", tc.wantWarn, joined)
		}
	}
	if tc.wantCode == "" && ref != nil {
		t.Fatalf("proceed case refused: %v", ref)
	}
	if tc.wantCode == "" {
		return
	}
	if ref == nil {
		t.Fatalf("refusal case proceeded, want %s", tc.wantCode)
	}
	got, ok := refusalCode(ref)
	if !ok || got != tc.wantCode {
		t.Fatalf("code=%q want %q (%v)", got, tc.wantCode, ref)
	}
	if tc.wantPiece != "" && !strings.Contains(ref.Error(), tc.wantPiece) {
		t.Errorf("refusal misses %q: %v", tc.wantPiece, ref)
	}
}

func TestFinalizerAlreadyPostedNamesOverride(t *testing.T) {
	t.Parallel()
	const head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	dir := t.TempDir()
	if err := writeTestFile(dir+"/post.json", `{"head":"`+head+`","posted_at":"t"}`); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	p := postTestState(dir, head, Flags{}, &warnings)
	p.req.Pr = "7"
	ref := p.finalizerGuard()
	if ref == nil {
		t.Fatal("same-SHA repost proceeded")
	}
	for _, piece := range []string{"--force", "--base-sha aaaaaaa", "fetch acme/app 7"} {
		if !strings.Contains(ref.Error(), piece) {
			t.Errorf("refusal misses %q: %v", piece, ref)
		}
	}
}

func postSplitState(warnings *[]string) *state {
	root := ""
	req := &Request{
		Runtime: &core.Runtime{
			Env:      map[string]string{},
			Now:      func() time.Time { return postTestTime },
			Progress: testProgress{warnings: warnings},
		},
		Root:      &root,
		Effective: core.Defaults(),
	}
	return &state{req: req, warnings: *warnings, controls: &controls.Snapshot{Dir: "no-snapshot"}}
}

func TestSplitPreFooterPassthrough(t *testing.T) {
	t.Parallel()
	var warnings []string
	p := postSplitState(&warnings)
	short := "> ✅ " + strings.Repeat("x", 100)
	if got := p.splitPreFooter(short); got != short {
		t.Errorf("short body split to %d chars", len(got))
	}
	if len(warnings) != 0 {
		t.Errorf("short body warned: %q", warnings)
	}
	if len(p.extraParts) != 0 {
		t.Errorf("short body stashed %d parts", len(p.extraParts))
	}
}

func TestSplitPreFooterSplits(t *testing.T) {
	t.Parallel()
	var warnings []string
	p := postSplitState(&warnings)
	big := strings.Repeat("z", hostingBodyLimit+1)
	got := p.splitPreFooter(big)
	if !strings.HasSuffix(got, splitFirstNote(2)) {
		t.Errorf("split head misses the continuation note: %.60q", got)
	}
	if !utf8.ValidString(got) {
		t.Errorf("split head is not valid UTF-8")
	}
	if len(p.extraParts) != 1 {
		t.Fatalf("split stashed %d parts, want 1", len(p.extraParts))
	}
	if !strings.Contains(strings.Join(warnings, "\n"), "split into 2 review comments") {
		t.Errorf("split warned nothing: %q", warnings)
	}
	assertSplitPart(t, got)
	for _, part := range p.extraParts {
		assertSplitPart(t, part)
	}
}

func TestSplitPreFooterMultibyte(t *testing.T) {
	t.Parallel()
	var warnings []string
	p := postSplitState(&warnings)
	multi := strings.Repeat("⚠️", hostingBodyLimit/4+10)
	got := p.splitPreFooter(multi)
	if !utf8.ValidString(got) {
		t.Errorf("multibyte split head is not valid UTF-8")
	}
	assertSplitPart(t, got)
	for _, part := range p.extraParts {
		assertSplitPart(t, part)
	}
}

func assertSplitPart(t *testing.T, part string) {
	t.Helper()
	if len(part) > hostingBodyLimit {
		t.Errorf("split part still %d chars", len(part))
	}
	if !utf8.ValidString(part) {
		t.Errorf("split part is not valid UTF-8")
	}
}

func TestSplitBodyParagraphs(t *testing.T) {
	t.Parallel()
	joined := strings.Repeat("a", 100) + "\n\n" + strings.Repeat("b", 100)
	if parts := splitBody(joined, 1000); len(parts) != 1 || parts[0] != joined {
		t.Errorf("fitting paragraphs split: %d parts", len(parts))
	}
	wide := strings.Repeat("c", 30) + "\n\n" + strings.Repeat("d", 30)
	parts := splitBody(wide, 40)
	if len(parts) != 2 {
		t.Fatalf("wide paragraphs gave %d parts, want 2", len(parts))
	}
	for _, part := range parts {
		if len(part) > 40 {
			t.Errorf("paragraph part %d chars over budget", len(part))
		}
	}
}

func TestSplitBodyRuneFallback(t *testing.T) {
	t.Parallel()
	single := strings.Repeat("e", 101)
	runeParts := splitBody(single, 40)
	if len(runeParts) != 3 {
		t.Fatalf("over-long paragraph gave %d parts, want 3", len(runeParts))
	}
	for _, part := range runeParts {
		if len(part) > 40 {
			t.Errorf("rune part %d chars over budget", len(part))
		}
	}
	if got := strings.Join(runeParts, ""); got != single {
		t.Errorf("rune chunks lose bytes")
	}
}

func TestSplitFollowPayload(t *testing.T) {
	t.Parallel()
	got := postPayload(splitFollowHead(2, 2)+"rest", eventComment, commitIDValue("abc"), []any{})
	for _, want := range []string{`"event": "COMMENT"`, `"comments": []`, "review body continued (part 2/2", `"commit_id": "abc"`} {
		if !strings.Contains(got, want) {
			t.Errorf("follow-up payload misses %s:\n%s", want, got)
		}
	}
}

func TestReviewID(t *testing.T) {
	t.Parallel()
	if id := reviewID(`{"id":101,"state":"commented"}`); id != "101" {
		t.Errorf("id=%q want 101", id)
	}
	if id := reviewID("not json"); id != "" {
		t.Errorf("garbage id=%q want empty", id)
	}
}

func TestFollowRefusal(t *testing.T) {
	t.Parallel()
	p := postSplitState(&[]string{})
	ref := p.followRefusal(2, 3, `{"id":101,"state":"commented"}`, "")
	if ref.Code != codePostFailed {
		t.Errorf("code=%q want post-failed", ref.Code)
	}
	for _, want := range []string{"follow-up part 2/3", "review 101"} {
		if !strings.Contains(ref.Message, want) {
			t.Errorf("refusal misses %q: %q", want, ref.Message)
		}
	}
}

func projectCommentFixture() *jq.Obj {
	m := jq.NewObj(fieldPath, "a.txt", fieldLine, 3, "side", "RIGHT",
		fieldBody, "seen", fieldSuggestion, "fix();", fieldStartLine, nil)
	m.Set("extra", "dropped-by-construction")
	return m
}

//nolint:revive // projection asserts every shipped and dropped key inline
func TestProjectCommentProjection(t *testing.T) {
	t.Parallel()
	m := projectCommentFixture()
	got := projectComment(m, "")
	if jq.R(mustGet(got)) != "seen\n\n```suggestion\nfix();\n```" {
		t.Errorf("suggestion body: %q", jq.R(mustGet(got)))
	}
	for _, k := range []string{fieldPath, fieldLine, "side", fieldBody} {
		if _, has := got.Get(k); !has {
			t.Errorf("projected comment misses %s", k)
		}
	}
	if _, has := got.Get(fieldStartLine); has {
		t.Errorf("null start_line shipped")
	}
	if _, has := got.Get("extra"); has {
		t.Errorf("unknown key shipped")
	}
	falsy := jq.NewObj(fieldPath, "a.txt", fieldBody, false)
	if v, has := projectComment(falsy, "").Get(fieldBody); !has || v != false {
		t.Errorf("false body dropped, want it kept: %v %v", v, has)
	}
}

func TestProjectCommentCounts(t *testing.T) {
	t.Parallel()
	m := projectCommentFixture()
	falsy := jq.NewObj(fieldPath, "a.txt", fieldBody, false)
	if n := countEmbedded([]any{m, falsy}); n != 1 {
		t.Errorf("embedded=%d want 1", n)
	}
	if keys := postCommentKeys([]any{projectComment(m, "")}); keys != "path,line,side,body" {
		t.Errorf("keys=%q", keys)
	}
	if keys := postCommentKeys(nil); keys != "" {
		t.Errorf("empty keys=%q", keys)
	}
}

func mustGet(m *jq.Obj) any {
	v, _ := m.Get(fieldBody)
	return v
}

//nolint:revive // malformed legs assert the reason and sidecar inline
func TestPostRecheckMalformed(t *testing.T) {
	t.Parallel()
	graphql := ghThreadsKey("1")
	for _, tc := range []struct {
		name   string
		stdout string
	}{
		{"garbage", "not json{{{"},
		{"nodata", `{"data":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmdr := &scriptCommander{
				t:   t,
				out: map[string]scriptResult{graphql: {stdout: tc.stdout, stderr: "boom-gh-stderr\n"}},
			}
			dir := t.TempDir()
			_, reason, err := recheckThreads(context.Background(), cmdr, nil, providerGitHub, "acme/app", "1", dir)
			if err == nil {
				t.Fatalf("%s: malformed threads proceeded", tc.name)
			}
			if reason != "boom-gh-stderr " {
				t.Errorf("%s: reason=%q want gh stderr flattened", tc.name, reason)
			}
			raw, rerr := os.ReadFile(dir + "/.recheck.err")
			if rerr != nil || string(raw) != "boom-gh-stderr\n" {
				t.Errorf("%s: .recheck.err=%q", tc.name, raw)
			}
		})
	}
}

func TestRunBadApprove(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{}}
	var warnings, human []string
	req := postTestReq(cmdr, Flags{Approve: "yes"}, &warnings, &human)
	_, ref := Run(context.Background(), req)
	if ref == nil || ref.Code != "bad-approve" {
		t.Fatalf("ref = %v, want bad-approve", ref)
	}
	if len(cmdr.calls) != 0 {
		t.Errorf("calls fired before the approve gate: %q", cmdr.calls)
	}
}

func TestRunCanceled(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{}}
	var warnings, human []string
	req := postTestReq(cmdr, Flags{Approve: "false"}, &warnings, &human)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, ref := Run(ctx, req)
	if ref == nil || ref.Code != "canceled" {
		t.Fatalf("ref = %v, want canceled", ref)
	}
	if len(cmdr.calls) != 0 {
		t.Errorf("calls fired after cancel: %q", cmdr.calls)
	}
}

func postBundle(t *testing.T, review string) {
	t.Helper()
	head := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	dir := ".verdict/state/7"
	if err := writeTestFile(dir+"/PR.json",
		`{"state":"OPEN","headRefOid":"`+head+`","baseRefOid":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",`+
			`"author":{"login":"someone-else"}`+`,"url":"https://github.com/acme/app/pull/7"}`); err != nil {
		t.Fatal(err)
	}
	if err := writeTestFile(dir+"/full.diff",
		"diff --git a/notes.txt b/notes.txt\nindex 1111111..2222222 100644\n"+
			"--- a/notes.txt\n+++ b/notes.txt\n@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n"); err != nil {
		t.Fatal(err)
	}
	if err := writeTestFile(dir+"/review.json", review); err != nil {
		t.Fatal(err)
	}
	seedPostControls(t, dir, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
}

const postReview = `{"schema_version":"1","body":"> ✅ Looks good — minor note below.","approved":false,` +
	`"comments":[{"path":"notes.txt","line":2,"side":"RIGHT","body":"Consider clarifying this line.",` +
	`"rigor":"pointed","severity":"informational"}],` +
	`"receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new line"}]}`

func decodePostedPayload(t *testing.T, raw string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("POST stdin is not one JSON object: %v\n%s", err, raw)
	}
	return doc
}

func decodeFindingsStore(t *testing.T, path string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var entries []map[string]any
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatalf("%s is not a findings array: %v\n%s", path, err, raw)
	}
	return entries
}

func postCommander(t *testing.T) *scriptCommander {
	t.Helper()
	threads := ghThreadsKey("7")
	out := map[string]scriptResult{
		"gh\x00api\x00repos/acme/app/pulls/7/reviews\x00--paginate":  {stdout: "[]"},
		"gh\x00api\x00repos/acme/app/pulls/7/comments\x00--paginate": {stdout: "[]"},
		"gh\x00api\x00repos/acme/app/pulls/7\x00--jq\x00.head.sha":   {stdout: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n"},
		"gh\x00api\x00user\x00--jq\x00.login":                        {stdout: "someone-else\n"},
		threads:                                                      {stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}}`},
		"gh\x00api\x00repos/acme/app/pulls/7/reviews\x00--method\x00POST\x00--input\x00-\x00--jq\x00" + postJQFilter: {
			stdout: `{"id":101,"state":"commented","html_url":"https://example.invalid/r/101","submitted_at":"2026-01-01T00:00:00Z"}`,
		},
	}
	return &scriptCommander{t: t, out: out}
}

//nolint:gocognit,revive,cyclop // dry-run asserts argv, stores, and streams inline
func TestRunDryRun(t *testing.T) {
	const head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	dir := t.TempDir()
	t.Chdir(dir)
	postBundle(t, postReview)
	cmdr := postCommander(t)
	var warnings, human []string
	req := postTestReq(cmdr, Flags{Approve: "false", ReviewFile: ".verdict/state/7/review.json", DryRun: true}, &warnings, &human)
	resp, ref := Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	if resp.Data == nil || !resp.Data.DryRun || resp.Data.Event != "COMMENT" || resp.Data.CommitID != head {
		t.Fatalf("data = %+v", resp.Data)
	}
	if resp.Data.Anchors.Kept != 1 {
		t.Errorf("anchors kept = %d, want 1", resp.Data.Anchors.Kept)
	}
	for _, want := range []string{
		"gh api repos/acme/app/pulls/7 --jq .head.sha",
	} {
		found := false
		for _, c := range cmdr.calls {
			if strings.Join(c, " ") == want {
				found = true
			}
		}
		if !found {
			t.Errorf("missing argv %q in %q", want, cmdr.calls)
		}
	}
	for _, c := range cmdr.calls {
		if strings.Contains(strings.Join(c, " "), "--method POST") {
			t.Errorf("dry-run posted: %q", c)
		}
	}
	entries := decodeFindingsStore(t, ".verdict/state/7/findings.dryrun.json")
	if len(entries) != 1 {
		t.Fatalf("findings.dryrun.json entries = %d, want 1: %v", len(entries), entries)
	}
	entry := entries[0]
	for key, want := range map[string]any{
		"path":   "notes.txt",
		"line":   float64(2),
		"side":   "RIGHT",
		"body":   "Consider clarifying this line.",
		"status": "open",
		"kind":   "inline",
	} {
		if got := entry[key]; got != want {
			t.Errorf("findings[0].%s = %v, want %v", key, got, want)
		}
	}
	sig, ok := entry["sig"].(string)
	if !ok || len(sig) != 40 {
		t.Errorf("findings[0].sig = %q, want a full 40-char sig", sig)
	}
	if _, err := os.Stat(".verdict/state/7/post.json"); !os.IsNotExist(err) {
		t.Errorf("dry-run wrote post.json")
	}
	if got := strings.Join(human, "\n"); !strings.Contains(got, "preflight:") {
		t.Errorf("human lines:\n%s", got)
	}
}

const dryRunSplitReview = `{"schema_version":"1","body":"> ✅ Looks good — minor notes below.","approved":false,` +
	`"comments":[{"path":"notes.txt","line":1,"side":"RIGHT","body":"Consider clarifying this line.",` +
	`"rigor":"pointed","severity":"informational"},` +
	`{"path":"notes.txt","line":3,"side":"RIGHT","body":"And this bottom line too.",` +
	`"rigor":"pointed","severity":"informational"},` +
	`{"path":"notes.txt","line":99,"side":"RIGHT","body":"This anchor sits outside every hunk.",` +
	`"rigor":"pointed","severity":"informational"}]}`

func TestRunDryRunAnchorsReachJSONPayload(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	postBundle(t, dryRunSplitReview)
	cmdr := postCommander(t)
	var warnings, human []string
	req := postTestReq(cmdr, Flags{Approve: "false", ReviewFile: ".verdict/state/7/review.json", DryRun: true}, &warnings, &human)
	resp, ref := Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	payload := jq.PrettyOrdered(RenderPostEnvelope(resp))
	var decoded struct {
		Data struct {
			Anchors struct {
				Kept  int `json:"kept"`
				Moved int `json:"moved"`
			} `json:"anchors"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
		t.Fatalf("--dry-run payload is not JSON: %v\n%s", err, payload)
	}
	if got := decoded.Data.Anchors; got.Kept != 2 || got.Moved != 1 {
		t.Fatalf("data.anchors = %+v, want 2 kept and 1 moved; payload:\n%s", got, payload)
	}
	if got := strings.Join(human, "\n"); !strings.Contains(got, "anchors: 2 inline, 1 moved") {
		t.Errorf("human preflight disagrees with the payload:\n%s", got)
	}
}

//nolint:gocognit,revive,cyclop // submit asserts POST stdin, the marker, and the receipt inline
func TestRunSubmit(t *testing.T) {
	const head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	dir := t.TempDir()
	t.Chdir(dir)
	postBundle(t, postReview)
	cmdr := postCommander(t)
	var warnings, human []string
	req := postTestReq(cmdr, Flags{Approve: "false", ReviewFile: ".verdict/state/7/review.json"}, &warnings, &human)
	resp, ref := Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	if resp.Data == nil || resp.Data.DryRun || resp.Data.PayloadHash == "" {
		t.Fatalf("data = %+v", resp.Data)
	}
	var posted []string
	for i, c := range cmdr.calls {
		if strings.Contains(strings.Join(c, " "), "--method POST") {
			posted = append(posted, cmdr.stdin[i])
		}
	}
	if len(posted) != 1 {
		t.Fatalf("reviews calls = %d, want 1", len(posted))
	}
	if !strings.HasSuffix(posted[0], "\n") || strings.HasSuffix(posted[0], "\n\n") {
		t.Errorf("POST stdin misses the single trailing newline: %q", posted[0])
	}
	marker := "<!-- verdict-review payload=" + resp.Data.PayloadHash + " head=" + strings.Repeat("a", 40) + " -->"
	if !strings.Contains(posted[0], marker) {
		t.Errorf("POST stdin misses the hidden repeat marker %q: %s", marker, posted[0])
	}
	payload := decodePostedPayload(t, posted[0])
	if payload["event"] != "COMMENT" {
		t.Errorf("posted event = %v, want COMMENT", payload["event"])
	}
	if payload["commit_id"] != head {
		t.Errorf("posted commit_id = %v, want %s", payload["commit_id"], head)
	}
	body, ok := payload["body"].(string)
	if !ok || !strings.HasPrefix(body, "> ℹ️ Informational findings only.\n") ||
		!strings.Contains(body, `\> ✅ Looks good — minor note below.`) {
		t.Errorf("posted body lost the verdict lead or review prose: %q", body)
	}
	wantComments := []any{map[string]any{
		"path": "notes.txt", "line": float64(2), "side": "RIGHT",
		"body": "Consider clarifying this line.\n\n<!-- verdict-finding sig=" +
			sig.Of("notes.txt"+"\n"+"\n"+"Consider clarifying this line.") + " -->",
	}}
	if !reflect.DeepEqual(payload["comments"], wantComments) {
		t.Errorf("posted comments = %#v, want %#v", payload["comments"], wantComments)
	}
	if _, err := os.Stat(".verdict/state/7/post.json"); err != nil {
		t.Errorf("missing post.json: %v", err)
	}
	if _, err := os.Stat(".verdict/state/7/.posted_" + resp.Data.PayloadHash); err != nil {
		t.Errorf("missing posted marker: %v", err)
	}
	if resp.Data.Review == nil {
		t.Errorf("data misses the accepted review")
	}
}

func postedReviews(cmdr *scriptCommander) int {
	n := 0
	for _, c := range cmdr.calls {
		if strings.Contains(strings.Join(c, " "), "--method POST") {
			n++
		}
	}
	return n
}

func pinnedPost(t *testing.T, review, hash string) (*core.RefusalError, int) {
	t.Helper()
	t.Chdir(t.TempDir())
	postBundle(t, review)
	cmdr := postCommander(t)
	var warnings, human []string
	req := postTestReq(cmdr, Flags{Approve: "false", ReviewFile: ".verdict/state/7/review.json"}, &warnings, &human)
	req.PinnedContentHash = hash
	_, ref := Run(context.Background(), req)
	return ref, postedReviews(cmdr)
}

func previewedHash(t *testing.T) string {
	t.Helper()
	t.Chdir(t.TempDir())
	postBundle(t, postReview)
	var warnings, human []string
	dry := postTestReq(postCommander(t), Flags{Approve: "false", ReviewFile: ".verdict/state/7/review.json", DryRun: true}, &warnings, &human)
	preview, ref := Run(context.Background(), dry)
	if ref != nil || preview.Data.RenderedHash == "" {
		t.Fatalf("dry-run = %+v, %v", preview, ref)
	}
	return preview.Data.RenderedHash
}

func TestPinnedDigestIsTheDigestOfTheBytesTheHostReceived(t *testing.T) {
	t.Chdir(t.TempDir())
	postBundle(t, postReview)
	var warnings, human []string
	dry := postTestReq(postCommander(t), Flags{Approve: "false", ReviewFile: ".verdict/state/7/review.json", DryRun: true}, &warnings, &human)
	preview, ref := Run(context.Background(), dry)
	if ref != nil {
		t.Fatalf("dry-run = %v", ref)
	}
	cmdr := postCommander(t)
	req := postTestReq(cmdr, Flags{Approve: "false", ReviewFile: ".verdict/state/7/review.json"}, &warnings, &human)
	if _, ref := Run(context.Background(), req); ref != nil {
		t.Fatalf("post = %v", ref)
	}
	var posted []string
	for _, in := range cmdr.stdin {
		if strings.Contains(in, `"event"`) {
			posted = append(posted, strings.TrimSuffix(in, "\n"))
		}
	}
	if len(posted) != 1 {
		t.Fatalf("the host received %d review bodies, want 1", len(posted))
	}
	if got := payloadsDigest(posted); got != preview.Data.RenderedHash {
		t.Errorf("digest of the bytes the host received = %q, preview pinned %q", got, preview.Data.RenderedHash)
	}
}

func TestRunSubmitPostsThePinnedContent(t *testing.T) {
	ref, posted := pinnedPost(t, postReview, previewedHash(t))
	if ref != nil || posted != 1 {
		t.Fatalf("pinned post = %v, host reviews = %d, want a post of 1", ref, posted)
	}
}

func TestRunSubmitRefusesChangedContent(t *testing.T) {
	hash := previewedHash(t)
	ref, posted := pinnedPost(t, strings.Replace(postReview, "Looks good", "Looks bad", 1), hash)
	if ref == nil || ref.Code != CodePostContentChanged {
		t.Fatalf("a post of changed content = %v, want %s", ref, CodePostContentChanged)
	}
	if posted != 0 {
		t.Errorf("changed-content reviews posted = %d, want 0", posted)
	}
	if _, err := os.Stat(".verdict/state/7/post.json"); err == nil {
		t.Error("a refused post wrote a post receipt")
	}
}

func (s *scriptCommander) result(key string) (scriptResult, bool) {
	res, ok := s.out[key]
	if !ok && strings.HasSuffix(key, "/comments?limit=50&page=1") {
		res, ok = s.out[strings.TrimSuffix(key, "?limit=50&page=1")]
	}
	if !ok && (key == "gh\x00api\x00repos/acme/app/pulls/7/reviews\x00--paginate" || key == "gh\x00api\x00repos/acme/app/pulls/7/comments\x00--paginate") {
		res = scriptResult{stdout: "[]"}
		ok = true
	}
	return res, ok
}
