package fetchcore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

func publicCall(url string) string {
	return strings.Join([]string{"curl", flagCurlDisable, flagCurlPublicFail, url}, "\x00")
}

func testkitDiff() string {
	return "diff --git a/notes.txt b/notes.txt\n" +
		"index 1111111..2222222 100644\n" +
		"--- a/notes.txt\n" +
		"+++ b/notes.txt\n" +
		"@@ -1,3 +1,3 @@\n" +
		" top\n" +
		"-old line\n" +
		"+new line\n" +
		" bottom\n"
}

func publicDiffCall() string {
	return strings.Join(
		[]string{"curl", flagCurlDisable, flagCurlPublicFail, flagH, publicDiffAccept, publicTestBase}, "\x00")
}

const publicTestBase = "https://api.github.com/repos/acme/app/pulls/7"

const publicMetaDoc = `{"number":7,"title":"Retry the upload","body":"Adds a retry.",` +
	`"state":"open","draft":false,"html_url":"https://github.com/acme/app/pull/7",` +
	`"user":{"login":"mate"},"labels":[{"name":"bug"},{"name":"infra"}],` +
	`"base":{"ref":"main","sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},` +
	`"head":{"ref":"feat/retry","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}`

const publicFilesDoc = `[{"filename":"notes.txt","status":"modified","additions":1,"deletions":1}]`

func publicRunCtx(t *testing.T, cmdr Commander) (*fetchRunCtx, string) {
	t.Helper()
	dir := t.TempDir()
	s, _ := newTestSession(cmdr)
	return &fetchRunCtx{runner: s, dir: dir, repo: "acme/app", pr: "7"}, dir
}

func TestPublicGitHubBackend(t *testing.T) {
	t.Parallel()
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		publicCall(publicTestBase): {stdout: publicMetaDoc},
		publicDiffCall():           {stdout: testkitDiff()},
		publicCall(publicPageURL(publicTestBase+publicFilesPath, 1)):    {stdout: publicFilesDoc},
		publicCall(publicPageURL(publicTestBase+publicReviewsPath, 1)):  {stdout: `[{"id":1}]`},
		publicCall(publicPageURL(publicTestBase+publicCommentsPath, 1)): {stdout: `[{"id":2}]`},
		"git\x00patch-id\x00--stable":                                   {stdout: testPatchID},
	}}
	ctx2, dir := publicRunCtx(t, cmdr)
	if err := fetchGitHubPublic(context.Background(), ctx2, &Request{Repo: "acme/app", Pr: "7"}); err != nil {
		t.Fatalf("fetchGitHubPublic: %v", err)
	}
	assertPublicArgv(t, cmdr)
	assertPublicPRJSON(t, dir)
	assertPublicSidecars(t, ctx2, dir)
}

func assertPublicArgv(t *testing.T, cmdr *scriptCommander) {
	t.Helper()
	want := []string{
		publicCall(publicTestBase),
		publicDiffCall(),
		publicCall(publicPageURL(publicTestBase+publicFilesPath, 1)),
		publicCall(publicPageURL(publicTestBase+publicReviewsPath, 1)),
		publicCall(publicPageURL(publicTestBase+publicCommentsPath, 1)),
	}
	if len(cmdr.calls) != len(want) {
		t.Fatalf("argv calls = %q, want %d", cmdr.calls, len(want))
	}
	for i, argv := range want {
		if got := strings.Join(cmdr.calls[i], "\x00"); got != argv {
			t.Errorf("argv %d = %q, want %q", i, got, argv)
		}
	}
	for i, stdin := range cmdr.stdin {
		if stdin != "" {
			t.Errorf("argv %d sent %q on stdin, want no credential document", i, stdin)
		}
	}
}

func assertPublicPRJSON(t *testing.T, dir string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "PR.json"))
	if err != nil {
		t.Fatalf("read PR.json: %v", err)
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		t.Fatalf("decode PR.json: %v", err)
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		t.Fatal("PR.json is not an object")
	}
	assertPublicPRFields(t, m)
	assertPublicFileRow(t, m)
}

func assertPublicFileRow(t *testing.T, m map[string]any) {
	t.Helper()
	files := jq.Elements(m[keyFiles])
	if len(files) != 1 {
		t.Fatalf("PR.json files = %d, want 1", len(files))
	}
	file, ok := jq.AsMap(files[0])
	if !ok {
		t.Fatalf("PR.json file row = %v, want an object", files[0])
	}
	for field, want := range map[string]string{keyPath: "notes.txt", keyStatus: statusModified} {
		if got := jq.StrOf(file[field]); got != want {
			t.Errorf("file %s = %q, want %q", field, got, want)
		}
	}
}

var publicPRFields = map[string]string{
	keyProvider: providerGitHub,
	keyTitle:    "Retry the upload",
	keyBaseRef:  "main",
	keyHeadRef:  "feat/retry",
	keyBaseSHA:  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	keyHeadSHA:  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	keyAuthor:   "mate",
	keyState:    stateOpen,
	keyURL:      "https://github.com/acme/app/pull/7",
}

func assertPublicPRFields(t *testing.T, m map[string]any) {
	t.Helper()
	for field, want := range publicPRFields {
		if got := jq.StrOf(m[field]); got != want {
			t.Errorf("PR.json %s = %q, want %q", field, got, want)
		}
	}
}

func assertPublicSidecars(t *testing.T, ctx2 *fetchRunCtx, dir string) {
	t.Helper()
	if got := readOptional(dir + suffixFullDiff); got != testkitDiff() {
		t.Errorf("full.diff = %q, want the served diff", got)
	}
	assertPublicFilesource(t, dir)
	assertListIDs(t, readOptional(dir+suffixReviewsJSON), "reviews.json", 1)
	assertListIDs(t, readOptional(dir+suffixInlineJSON), "inline.json", 2)
	threads := readOptional(dir + suffixThreadsJSON)
	if !strings.Contains(threads, `"truncated": true`) {
		t.Errorf("threads.json = %q, want a truncated empty feed", threads)
	}
	assertWarning(t, *ctx2.runner.warnings, msgPublicThreads)
}

func assertListIDs(t *testing.T, raw, name string, want int) {
	t.Helper()
	doc, err := jq.Decode([]byte(raw))
	if err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
	items := jq.Elements(doc)
	if len(items) != 1 {
		t.Fatalf("%s = %q, want one entry", name, raw)
	}
	entry, ok := jq.AsMap(items[0])
	if !ok {
		t.Fatalf("%s entry = %v, want an object", name, items[0])
	}
	got, ok := jq.IntOf(entry["id"])
	if !ok || got != want {
		t.Errorf("%s id = %v (readable %v), want %d", name, entry["id"], ok, want)
	}
}

func assertPublicFilesource(t *testing.T, dir string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, publicFilesourceFile))
	if err != nil {
		t.Fatalf("read filesource.json: %v", err)
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		t.Fatalf("decode filesource.json: %v", err)
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		t.Fatal("filesource.json is not an object")
	}
	if got := jq.StrOf(m[keySource]); got != publicFilesSource {
		t.Errorf("filesource source = %q, want %q", got, publicFilesSource)
	}
}

func TestPublicFailedFilePageMarksTheListCut(t *testing.T) {
	t.Parallel()
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		publicCall(publicTestBase): {stdout: publicMetaDoc},
		publicDiffCall():           {stdout: testkitDiff()},
		publicCall(publicPageURL(publicTestBase+publicFilesPath, 1)):    {fail: true, stderr: "curl: (22) 503"},
		publicCall(publicPageURL(publicTestBase+publicReviewsPath, 1)):  {stdout: `[]`},
		publicCall(publicPageURL(publicTestBase+publicCommentsPath, 1)): {stdout: `[]`},
		"git\x00patch-id\x00--stable":                                   {stdout: testPatchID},
	}}
	ctx2, dir := publicRunCtx(t, cmdr)
	if err := fetchGitHubPublic(context.Background(), ctx2, &Request{Repo: "acme/app", Pr: "7"}); err != nil {
		t.Fatalf("fetchGitHubPublic: %v", err)
	}
	warns := strings.Join(*ctx2.runner.warnings, "\n")
	if !strings.Contains(warns, "file list page 1 failed") {
		t.Errorf("warnings = %q, want the failed file-list page named", warns)
	}
	assertReceiptCut(t, dir+publicFilesourceFile, "filesource.json")
	assertReceiptCut(t, dir+"/PR.json", "PR.json")
}

func assertReceiptCut(t *testing.T, path, name string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		t.Fatalf("%s is not an object", name)
	}
	if m["truncated"] != true {
		t.Errorf("%s truncated = %v, want true (the page read failed)", name, m["truncated"])
	}
}

func TestPublicMetaShape(t *testing.T) {
	t.Parallel()
	if err := publicMetaShape(mustDoc(t, `{"number":7,"base":{"sha":"bbbb"},"head":{"sha":"aaaa"}}`)); err != nil {
		t.Fatalf("publicMetaShape(complete) = %v, want nil", err)
	}
	for _, tc := range []struct{ name, doc string }{
		{"empty object", `{}`},
		{"no number", `{"base":{"sha":"bbbb"},"head":{"sha":"aaaa"}}`},
		{"zero number", `{"number":0,"base":{"sha":"bbbb"},"head":{"sha":"aaaa"}}`},
		{"no base sha", `{"number":7,"base":{},"head":{"sha":"aaaa"}}`},
		{"no head sha", `{"number":7,"base":{"sha":"bbbb"},"head":{}}`},
		{"no commits", `{"number":7}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertMalformedRefused(t, tc.doc)
		})
	}
}

func assertMalformedRefused(t *testing.T, doc string) {
	t.Helper()
	err := publicMetaShape(mustDoc(t, doc))
	if err == nil {
		t.Fatalf("publicMetaShape(%s) = nil, want a refusal", doc)
	}
	if !strings.Contains(err.Error(), "public API answered no") {
		t.Errorf("error = %v, want it to name the missing field", err)
	}
	if _, nerr := normalizeGitHubPublic(doc, nil, false); nerr == nil {
		t.Errorf("normalizeGitHubPublic(%s) normalized a malformed document", doc)
	}
}

func mustDoc(t *testing.T, raw string) map[string]any {
	t.Helper()
	doc, err := normDoc(raw)
	if err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return doc
}

func TestPublicCurlKeepsStderr(t *testing.T) {
	t.Parallel()
	if !strings.Contains(flagCurlPublicFail, "S") || !strings.Contains(flagCurlPublicFail, "f") {
		t.Errorf("flagCurlPublicFail = %q, want both -S (show errors) and -f (fail on status)", flagCurlPublicFail)
	}
	ref := publicRefusal("curl: (22) The requested URL returned error: 404", "GitHub PR")
	if !strings.Contains(ref.Message, "missing or private") {
		t.Errorf("message = %q, want the real curl line classified as not-found", ref.Message)
	}
	for _, line := range []string{
		"curl: (22) The requested URL returned error: 403",
		"curl: (22) The requested URL returned error: 429",
	} {
		if got := publicRefusal(line, "GitHub PR"); !strings.Contains(got.Message, "capped at 60 requests/hour") {
			t.Errorf("message(%q) = %q, want the cap advice", line, got.Message)
		}
	}
}

func TestPublicRefusalAdvice(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		stderr   string
		want     []string
		verboten []string
	}{
		{
			name:     "rate limited 403",
			stderr:   "curl: (22) The requested URL returned error: 403",
			want:     []string{"capped at 60 requests/hour", "gh auth login"},
			verboten: []string{"missing or private"},
		},
		{
			name:   "rate limited 429",
			stderr: "curl: (22) The requested URL returned error: 429",
			want:   []string{"capped at 60 requests/hour"},
		},
		{
			name:   "rate limit note",
			stderr: "API rate limit exceeded for 203.0.113.7",
			want:   []string{"capped at 60 requests/hour", "gh auth login"},
		},
		{
			name:     "not found",
			stderr:   "curl: (22) The requested URL returned error: 404",
			want:     []string{"missing or private", "gh auth login"},
			verboten: []string{"capped at", "wait"},
		},
		{
			name:     "other failure",
			stderr:   "curl: (7) Failed to connect to api.github.com port 443",
			want:     []string{"Failed to connect"},
			verboten: []string{"capped at", "missing or private", "gh auth login"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertRefusalAdvice(t, tc.stderr, tc.want, tc.verboten)
		})
	}
}

func assertRefusalAdvice(t *testing.T, stderr string, want, verboten []string) {
	t.Helper()
	ref := publicRefusal(stderr, "GitHub PR")
	if ref.Code != CodeFetchFailed {
		t.Errorf("code = %q, want %q", ref.Code, CodeFetchFailed)
	}
	for _, line := range want {
		if !strings.Contains(ref.Message, line) {
			t.Errorf("message = %q, want it to name %q", ref.Message, line)
		}
	}
	for _, line := range verboten {
		if strings.Contains(ref.Message, line) {
			t.Errorf("message = %q, want no %q for this cause", ref.Message, line)
		}
	}
}

func fullPageDoc(start int) string {
	rows := make([]string, 0, publicPerPage)
	for i := range publicPerPage {
		rows = append(rows, fmt.Sprintf(`{"id":%d,"filename":"f%d.txt","status":"modified"}`, start+i, start+i))
	}
	return "[" + strings.Join(rows, ",") + "]"
}

func TestPublicFileWalkExhaustedIsTruncated(t *testing.T) {
	t.Parallel()
	out := map[string]scriptResult{}
	for page := 1; page <= providerMaxPages; page++ {
		out[publicCall(publicPageURL(publicTestBase+publicFilesPath, page))] = scriptResult{stdout: fullPageDoc(page * publicPerPage)}
	}
	ctx2, dir := publicRunCtx(t, &scriptCommander{t: t, out: out})
	files, truncated, ref := publicFiles(t.Context(), ctx2.runner, dir, publicTestBase)
	if ref != nil {
		t.Fatalf("publicFiles refused: %v", ref)
	}
	if !truncated {
		t.Error("truncated = false, want true for a walk that ran out of pages")
	}
	if len(files) != providerMaxPages*publicPerPage {
		t.Errorf("files = %d, want %d", len(files), providerMaxPages*publicPerPage)
	}
	assertReceiptCut(t, dir+publicFilesourceFile, "filesource.json")
}

func TestPublicListWalkExhaustedWarns(t *testing.T) {
	t.Parallel()
	out := map[string]scriptResult{}
	for page := 1; page <= providerMaxPages; page++ {
		out[publicCall(publicPageURL(publicTestBase+publicReviewsPath, page))] = scriptResult{stdout: fullPageDoc(page * publicPerPage)}
		out[publicCall(publicPageURL(publicTestBase+publicCommentsPath, page))] = scriptResult{stdout: `[]`}
	}
	ctx2, dir := publicRunCtx(t, &scriptCommander{t: t, out: out})
	if ref := publicLists(t.Context(), ctx2.runner, dir, publicTestBase); ref != nil {
		t.Fatalf("publicLists refused: %v", ref)
	}
	warns := strings.Join(*ctx2.runner.warnings, "\n")
	want := "is longer than 10 pages — the list is incomplete"
	if !strings.Contains(warns, want) {
		t.Errorf("warnings = %q, want it to carry %q", warns, want)
	}
	if strings.Count(warns, want) != 1 {
		t.Errorf("warnings = %q, want the incomplete-list note exactly once (the comments list ended short)", warns)
	}
}

func TestPublicMergedState(t *testing.T) {
	t.Parallel()
	const mergedDoc = `{"number":7,"title":"Retry the upload","state":"closed","merged":true,` +
		`"html_url":"https://github.com/acme/app/pull/7",` +
		`"base":{"ref":"main","sha":"bbbb"}, "head":{"ref":"feat/retry","sha":"aaaa"}}`
	doc, err := normalizeGitHubPublic(mergedDoc, nil, false)
	if err != nil {
		t.Fatalf("normalizeGitHubPublic: %v", err)
	}
	if got, _ := doc.Get(keyState); jq.StrOf(got) != stateMerged {
		t.Errorf("state = %v, want %q", got, stateMerged)
	}
	closed, err := normalizeGitHubPublic(
		`{"number":7,"state":"closed","merged":false,"base":{"sha":"b"},"head":{"sha":"a"}}`, nil, false)
	if err != nil {
		t.Fatalf("normalizeGitHubPublic (closed): %v", err)
	}
	if got, _ := closed.Get(keyState); jq.StrOf(got) != stateClosed {
		t.Errorf("closed state = %v, want %q", got, stateClosed)
	}
}

func TestPublicCancelIsNotARateLimit(t *testing.T) {
	t.Parallel()
	reads := map[string]func(context.Context, *fetchRunCtx) error{
		"meta read": func(ctx context.Context, ctx2 *fetchRunCtx) error {
			_, err := publicMeta(ctx, ctx2.runner, ctx2.dir, "acme/app", "7", publicTestBase)
			return err
		},
		"diff read": func(ctx context.Context, ctx2 *fetchRunCtx) error {
			return publicDiff(ctx, ctx2.runner, ctx2.dir, publicTestBase)
		},
	}
	for name, read := range reads {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertCancelRefusal(t, read)
		})
	}
}

func assertCancelRefusal(t *testing.T, read func(context.Context, *fetchRunCtx) error) {
	t.Helper()
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		publicCall(publicTestBase): {fail: true, stderr: "curl: (22) 403"},
		publicDiffCall():           {fail: true, stderr: "curl: (22) 403"},
	}}
	ctx2, _ := publicRunCtx(t, cmdr)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ref, ok := errors.AsType[*core.RefusalError](read(ctx, ctx2))
	if !ok {
		t.Fatalf("err = %v, want a typed refusal", read(ctx, ctx2))
	}
	if ref.Code != codeCanceled {
		t.Errorf("code = %q, want %q", ref.Code, codeCanceled)
	}
	if strings.Contains(ref.Message, "capped at") || strings.Contains(ref.Message, "gh auth login") {
		t.Errorf("message = %q, want no anonymous rate-limit remedy for a cancel", ref.Message)
	}
}

func TestPublicPagingStopsOnCancel(t *testing.T) {
	t.Parallel()
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		publicCall(publicPageURL(publicTestBase+publicFilesPath, 1)):   {fail: true, stderr: "curl: (22) 403"},
		publicCall(publicPageURL(publicTestBase+publicReviewsPath, 1)): {fail: true},
	}}
	ctx2, dir := publicRunCtx(t, cmdr)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, ref := publicFiles(ctx, ctx2.runner, dir, publicTestBase); ref == nil || ref.Code != codeCanceled {
		t.Errorf("publicFiles ref = %v, want %q", ref, codeCanceled)
	}
	if ref := publicLists(ctx, ctx2.runner, dir, publicTestBase); ref == nil || ref.Code != codeCanceled {
		t.Errorf("publicLists ref = %v, want %q", ref, codeCanceled)
	}
	for _, name := range []string{suffixReviewsJSON, suffixInlineJSON} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s was written for a canceled read", name)
		}
	}
}

func TestPublicGitHubBackendNeedsCurl(t *testing.T) {
	t.Parallel()
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{}, tools: map[string]bool{}}
	ctx2, _ := publicRunCtx(t, cmdr)
	err := fetchGitHubPublic(context.Background(), ctx2, &Request{Repo: "acme/app", Pr: "7"})
	mt, ok := errors.AsType[*core.MissingToolError](err)
	if !ok || mt.Tool != binCurl {
		t.Fatalf("err = %v, want a missing-tool error for curl", err)
	}
	if len(cmdr.calls) != 0 {
		t.Errorf("calls = %q, want none before the tool gate", cmdr.calls)
	}
}

func TestFetchProviderBundleDispatchesPublicRead(t *testing.T) {
	t.Parallel()
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{}, tools: map[string]bool{}}
	ctx2, _ := publicRunCtx(t, cmdr)
	_, _, err := fetchProviderBundle(context.Background(), ctx2,
		&Request{Repo: "acme/app", Pr: "7"}, &Flags{Provider: providerGitHub, PublicRead: true})
	if _, ok := errors.AsType[*core.MissingToolError](err); !ok {
		t.Fatalf("public read err = %v, want the missing-curl tool gate", err)
	}
	_, _, err = fetchProviderBundle(context.Background(), ctx2,
		&Request{Repo: "acme/app", Pr: "7"}, &Flags{Provider: providerGitHub})
	ref, ok := errors.AsType[*core.RefusalError](err)
	if !ok || ref.Code != codeBadProvider {
		t.Fatalf("plain github run err = %v, want bad-provider", err)
	}
}

func TestPublicBackendSelection(t *testing.T) {
	t.Parallel()
	cmdr := &scriptCommander{t: t, tools: map[string]bool{binCurl: true}, out: map[string]scriptResult{
		publicCall(publicTestBase): {stderr: "curl: (22) 404", fail: true},
	}}
	ctx2, _ := publicRunCtx(t, cmdr)
	st := &state{req: &Request{Repo: "acme/app", Pr: "7"}}
	_, _, err := st.backend(context.Background(), ctx2, st.req,
		&Flags{Provider: providerGitHub, PublicRead: true}, &budgetState{})
	ref, ok := errors.AsType[*core.RefusalError](err)
	if !ok || ref.Code != CodeFetchFailed || !strings.Contains(ref.Message, "public API") {
		t.Fatalf("backend err = %v, want the anonymous read's own refusal", err)
	}
	if len(cmdr.calls) == 0 || cmdr.calls[0][0] != binCurl {
		t.Fatalf("first call = %q, want the anonymous curl read", cmdr.calls)
	}
}

func TestNoRepoLayerReadsAbsentControls(t *testing.T) {
	t.Parallel()
	const base = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	dir := t.TempDir()
	cmdr := failGit(t, dir, base)
	s, _ := newTestSession(cmdr)
	ctx2 := &fetchRunCtx{runner: s, dir: dir, runCfg: &runConfig{optional: true}}
	if err := resolveControls(context.Background(), ctx2, "", dir, base, false, false); err != nil {
		t.Fatalf("optional controls: %v", err)
	}
	assertAbsentControls(t, s, "an unreadable base")
	if len(cmdr.calls) != 0 {
		t.Errorf("calls = %q, want none: a run with no repository layer lists nothing", cmdr.calls)
	}
	strict, _ := newTestSession(failGit(t, dir, base))
	ctx2 = &fetchRunCtx{runner: strict, dir: dir, runCfg: &runConfig{}}
	err := resolveControls(context.Background(), ctx2, "", dir, base, false, false)
	ref, ok := errors.AsType[*core.RefusalError](err)
	if !ok || ref.Code != controls.CodeUnavailable {
		t.Fatalf("strict controls err = %v, want %s", err, controls.CodeUnavailable)
	}
}

func TestOptionalControlsIgnoreACloneHoldingTheBase(t *testing.T) {
	t.Parallel()
	const base = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	dir := t.TempDir()
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		"git\x00-C\x00" + dir + "\x00ls-tree\x00-lz\x00" + base + "\x00--\x00" +
			strings.Join(controls.Inventory, "\x00"): {
			stdout: controls.Inventory[0] + " blob\x00123\t" + controls.Inventory[0] + "\x00",
		},
	}}
	s, _ := newTestSession(cmdr)
	ctx2 := &fetchRunCtx{runner: s, dir: dir, runCfg: &runConfig{optional: true}}
	if err := resolveControls(context.Background(), ctx2, "", dir, base, false, false); err != nil {
		t.Fatalf("optional controls: %v", err)
	}
	assertAbsentControls(t, s, "a clone holding the base commit")
	if len(cmdr.calls) != 0 {
		t.Errorf("calls = %q, want none: the checkout's controls are not this PR's", cmdr.calls)
	}
}

func failGit(t *testing.T, dir, base string) *scriptCommander {
	t.Helper()
	return &scriptCommander{t: t, out: map[string]scriptResult{
		"git\x00-C\x00" + dir + "\x00ls-tree\x00-lz\x00" + base + "\x00--\x00" +
			strings.Join(controls.Inventory, "\x00"): {
			stderr: "fatal: not a git repository", fail: true,
		},
	}}
}

func assertAbsentControls(t *testing.T, s *session, reason string) {
	t.Helper()
	if used := s.controls.Used(); used != 0 {
		t.Errorf("optional snapshot used = %d files, want none (%s)", used, reason)
	}
	if _, ok := s.controls.ReadFile("config.json"); ok {
		t.Errorf("optional snapshot carries a config control from %s", reason)
	}
}

func TestNoRepoLayerCancelIsNotAnAbsentLayer(t *testing.T) {
	t.Parallel()
	const base = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	dir := t.TempDir()
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		"git\x00-C\x00" + dir + "\x00ls-tree\x00-lz\x00" + base + "\x00--\x00" +
			strings.Join(controls.Inventory, "\x00"): {fail: true},
	}}
	s, _ := newTestSession(cmdr)
	ctx2 := &fetchRunCtx{runner: s, dir: dir, runCfg: &runConfig{optional: true}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := resolveControls(ctx, ctx2, "", dir, base, false, false)
	ref, ok := errors.AsType[*core.RefusalError](err)
	if !ok {
		t.Fatalf("err = %v, want a typed refusal", err)
	}
	if ref.Code != controls.CodeCanceled {
		t.Errorf("code = %q, want %q for a stopped optional read", ref.Code, controls.CodeCanceled)
	}
}

func TestReadBaseOptionalReadsNoPolicy(t *testing.T) {
	t.Parallel()
	const base = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	dir := t.TempDir()
	key := "git\x00-C\x00" + dir + "\x00ls-tree\x00-lz\x00" + base + "\x00--\x00" + config.ConfigPath
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		key: {stderr: "fatal: not a git repository", fail: true},
	}}
	found, ref := config.ReadBaseOptional(context.Background(), cmdr, "", dir, base)
	if ref != nil {
		t.Fatalf("optional base: %v", ref)
	}
	if found.Present {
		t.Error("optional base read a document, want none")
	}
	if len(cmdr.calls) != 0 {
		t.Errorf("calls = %q, want none: an absent repository layer reads no checkout at all", cmdr.calls)
	}
	if _, ref := config.ReadBase(context.Background(), cmdr, "", dir, base); ref == nil {
		t.Fatal("strict base read succeeded on an unreadable base")
	}
}

func TestOptionalBaseIgnoresACloneHoldingTheBaseCommit(t *testing.T) {
	t.Parallel()
	const base = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	dir := t.TempDir()
	key := "git\x00-C\x00" + dir + "\x00ls-tree\x00-lz\x00" + base + "\x00--\x00" + config.ConfigPath
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		key: {stdout: config.ConfigPath + " blob\x00123\t" + config.ConfigPath + "\x00"},
	}}
	rc := &runConfig{optional: true, root: dir}
	found, ref := rc.readBase(context.Background(), cmdr, "acme/app", base)
	if ref != nil {
		t.Fatalf("optional base: %v", ref)
	}
	if found.Present {
		t.Error("optional base read the checkout's policy, want the empty result")
	}
	if len(cmdr.calls) != 0 {
		t.Errorf("calls = %q, want none for a run with no repository layer", cmdr.calls)
	}
}
