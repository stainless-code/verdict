package postcore

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	conformancePost             = "post"
	conformanceInlineAnchors    = "inline_anchors"
	conformanceApprove          = "approve"
	conformanceRequestChanges   = "request_changes"
	conformanceThreadResolution = "thread_resolution"
)

var conformanceColumns = []string{
	conformancePost, conformanceInlineAnchors,
	conformanceApprove, conformanceRequestChanges,
}

var conformanceSubmitColumns = conformanceColumns[:4]

const (
	conformanceHead      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	conformanceBase      = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	conformancePath      = "notes.txt"
	conformanceLine      = 2
	conformanceStartLine = 1
)

const conformanceGitHubReview = "gh\x00api\x00repos/acme/app/pulls/7/reviews\x00--method\x00POST\x00--input\x00-\x00--jq\x00" + postJQFilter

const conformanceGitHubLogin = "gh\x00api\x00user\x00--jq\x00.login"

const conformanceArgvSep = "\x00"

const conformanceCommentScenario = "comment"

const conformanceReview = `{"schema_version":"1","body":"> ✅ Looks good — minor note below.","approved":false,` +
	`"comments":[{"path":"` + conformancePath + `","line":2,"start_line":1,"side":"RIGHT",` +
	`"body":"Consider clarifying this line.","quote":"new line",` +
	`"rigor":"pointed","severity":"informational"}],` +
	`"receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new line"}]}`

type hostConformance struct {
	gaps        map[string]string
	partial     map[string]string
	wireEvent   map[string]string
	env         map[string]string
	provider    string
	noSubmitDoc string
	bodyArgv    string
	anchorArgv  string
	approveArgv string
	lineField   string
}

func conformanceRows() []*hostConformance {
	return []*hostConformance{
		{
			provider: providerGitHub,
			bodyArgv: conformanceGitHubReview,
		},
		{
			provider:    providerGitLab,
			bodyArgv:    gitlabNotesArgv,
			anchorArgv:  gitlabDiscussionsArgv,
			approveArgv: gitlabApproveArgv,
			gaps:        map[string]string{conformanceRequestChanges: "no request-changes review event"},
			partial:     map[string]string{conformanceInlineAnchors: "multi-line"},
		},
		{
			provider:  providerForgejo,
			bodyArgv:  conformanceForgejoWrite,
			env:       conformanceForgejoEnv(),
			wireEvent: map[string]string{eventApprove: "APPROVED"},
			lineField: "new_position",
			partial:   map[string]string{conformanceInlineAnchors: "multi-line"},
		},
		{
			provider:    providerBitbucket,
			bodyArgv:    conformanceBitbucketWrite,
			approveArgv: conformanceBitbucketApprove,
			env:         conformanceBitbucketEnv(),
			gaps:        map[string]string{conformanceRequestChanges: "no request-changes review event"},
			partial:     map[string]string{conformanceInlineAnchors: "multi-line"},
		},
		{
			provider: providerAzure,
			bodyArgv: conformanceAzureWrite,
			env:      conformanceAzureEnv(),
			gaps: map[string]string{
				conformanceApprove:        "no approve review event",
				conformanceRequestChanges: "no request-changes review event",
			},
			partial: map[string]string{conformanceInlineAnchors: "multi-line"},
		},
		{
			provider:    "gitcafe",
			noSubmitDoc: "no submit path",
		},
	}
}

const (
	conformanceForgejoBase = "https://forgejo.invalid/api/v1/repos/acme/app/pulls/7"
	conformanceForgejoRead = "curl\x00--config\x00-\x00-sf\x00"

	conformanceForgejoPull     = conformanceForgejoRead + conformanceForgejoBase
	conformanceForgejoUser     = conformanceForgejoRead + "https://forgejo.invalid/api/v1/user"
	conformanceForgejoReviews  = conformanceForgejoRead + "-i\x00" + conformanceForgejoBase + "/reviews?limit=50&page=1"
	conformanceForgejoComments = conformanceForgejoRead + conformanceForgejoBase + "/reviews/301/comments"
	conformanceForgejoWrite    = "curl\x00--config\x00" + configPlaceholder + "\x00-sS\x00-i\x00" +
		"-H\x00Content-Type: application/json\x00-X\x00POST\x00--data-binary\x00@-\x00" +
		conformanceForgejoBase + "/reviews"
)

func conformanceForgejoEnv() map[string]string {
	return map[string]string{"FORGEJO_HOST": "https://forgejo.invalid", "FORGEJO_TOKEN": "conformance-token"}
}

const (
	conformanceBitbucketBase   = "https://api.bitbucket.org/2.0/repositories/acme/app/pullrequests/7"
	conformanceBitbucketRead   = "curl\x00--config\x00-\x00-sf\x00"
	conformanceBitbucketFollow = "curl\x00--config\x00-\x00-sfL\x00"

	conformanceBitbucketPull  = conformanceBitbucketRead + conformanceBitbucketBase
	conformanceBitbucketUser  = conformanceBitbucketRead + "https://api.bitbucket.org/2.0/user"
	conformanceBitbucketList  = conformanceBitbucketFollow + conformanceBitbucketBase + "/comments?pagelen=100"
	conformanceBitbucketWrite = "curl\x00--config\x00" + configPlaceholder + "\x00-sS\x00-i\x00" +
		"-H\x00Content-Type: application/json\x00-X\x00POST\x00--data-binary\x00@-\x00" +
		conformanceBitbucketBase + "/comments"
	conformanceBitbucketApprove = "curl\x00--config\x00" + configPlaceholder + "\x00-sS\x00-i\x00" +
		"-H\x00Content-Type: application/json\x00-X\x00POST\x00--data-binary\x00@-\x00" +
		conformanceBitbucketBase + "/approve"
)

func conformanceBitbucketEnv() map[string]string {
	return map[string]string{"BITBUCKET_TOKEN": "conformance-token"}
}

const (
	conformanceAzureOrg  = "https://dev.azure.com/acme"
	conformanceAzureBase = conformanceAzureOrg + "/acme/_apis/git/repositories/app/pullRequests/7"
	conformanceAzureRead = "az\x00rest\x00--method\x00get\x00--resource\x00499b84ac-1321-427f-aa17-267ca6975798\x00--url\x00"

	conformanceAzurePull     = conformanceAzureRead + conformanceAzureBase + "?api-version=7.1"
	conformanceAzureThreads  = conformanceAzureRead + conformanceAzureBase + "/threads?api-version=7.1"
	conformanceAzureIdentity = conformanceAzureRead + conformanceAzureOrg + "/_apis/connectionData?api-version=7.1-preview.1"
	conformanceAzureWrite    = "az\x00rest\x00--method\x00post\x00--resource\x00499b84ac-1321-427f-aa17-267ca6975798\x00--url\x00" + conformanceAzureBase +
		"/threads?api-version=7.1\x00--headers\x00Content-Type=application/json\x00--body\x00@" + bodyPlaceholder
)

func conformanceAzureEnv() map[string]string {
	return map[string]string{"AZURE_DEVOPS_ORG": conformanceAzureOrg}
}

func TestProviderConformance(t *testing.T) {
	docs := conformanceManual(t)
	for _, row := range conformanceRows() {
		t.Run(row.provider, func(t *testing.T) {
			t.Parallel()
			conformanceCheckHost(t, docs, row)
		})
	}
}

const (
	conformanceGitHubResolveArgv = "gh\x00api\x00graphql\x00-f\x00query=" + queryResolveThread +
		"\x00-f\x00threadId=PRRT_kwDOacme"
	conformanceGitLabResolveArgv = "glab\x00api\x00projects/acme%2Fapp/merge_requests/7/discussions/d1?resolved=true" +
		"\x00--method\x00PUT"
)

func TestThreadResolutionConformance(t *testing.T) {
	t.Parallel()
	for _, row := range conformanceRows() {
		caps := core.CapabilitiesFor(row.provider)
		_, _, resolver := hostFor(row.provider)
		if caps.ThreadResolution != (resolver != nil) {
			t.Errorf("%s: thread_resolution = %v, resolver present = %v",
				row.provider, caps.ThreadResolution, resolver != nil)
		}
	}
}

//nolint:revive // the resolve matrix reads as one assertion block
func TestThreadResolveArgv(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		provider, threadID, argv, answer string
	}{
		{
			provider: providerGitHub, threadID: "PRRT_kwDOacme", argv: conformanceGitHubResolveArgv,
			answer: `{"data":{"resolveReviewThread":{"thread":{"id":"PRRT_kwDOacme","isResolved":true}}}}`,
		},
		{
			provider: providerGitLab, threadID: "d1", argv: conformanceGitLabResolveArgv,
			answer: `{"id":"d1","notes":[{"id":101,"system":false,"resolvable":true,"resolved":true}]}`,
		},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			t.Parallel()
			cmdr := &scriptCommander{t: t, out: map[string]scriptResult{tc.argv: {stdout: tc.answer}}}
			if ref := ResolveThread(context.Background(), cmdr, tc.provider, nil, "acme/app", "7", tc.threadID); ref != nil {
				t.Fatalf("ResolveThread refusal: %s: %s", ref.Code, ref.Message)
			}
			if len(cmdr.calls) != 1 {
				t.Fatalf("calls = %d, want 1: %q", len(cmdr.calls), cmdr.calls)
			}
			if got := strings.Join(cmdr.calls[0], conformanceArgvSep); got != tc.argv {
				t.Errorf("argv = %q, want %q", got, tc.argv)
			}
		})
	}
}

func TestThreadResolveHoldsTheAnswer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ provider, threadID, argv, answer string }{
		{providerGitHub, "PRRT_kwDOacme", conformanceGitHubResolveArgv, `{"data":{"resolveReviewThread":{"thread":{"id":"PRRT_kwDOacme","isResolved":false}}}}`},
		{providerGitLab, "d1", conformanceGitLabResolveArgv, `{"id":"d1","notes":[{"id":101,"system":false,"resolved":false}]}`},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			t.Parallel()
			cmdr := &scriptCommander{t: t, out: map[string]scriptResult{tc.argv: {stdout: tc.answer}}}
			ref := ResolveThread(context.Background(), cmdr, tc.provider, nil, "acme/app", "7", tc.threadID)
			if ref == nil || ref.Code != codeThreadsFailed {
				t.Fatalf("refusal = %+v, want %s", ref, codeThreadsFailed)
			}
		})
	}
}

//nolint:revive // the refusal matrix reads as one assertion block
func TestThreadResolveRefusals(t *testing.T) {
	t.Parallel()
	t.Run("forgejo", func(t *testing.T) {
		t.Parallel()
		cmdr := &scriptCommander{t: t, out: map[string]scriptResult{}}
		ref := ResolveThread(context.Background(), cmdr, providerForgejo,
			conformanceForgejoEnv(), "acme/app", "7", "401")
		if ref == nil || ref.Code != "provider-unimplemented" {
			t.Fatalf("refusal = %+v, want provider-unimplemented", ref)
		}
		if len(cmdr.calls) != 0 {
			t.Errorf("a host without a resolver fired %d call(s): %q", len(cmdr.calls), cmdr.calls)
		}
	})
	t.Run("no commander", func(t *testing.T) {
		t.Parallel()
		ref := ResolveThread(context.Background(), nil, providerGitHub, nil, "acme/app", "7", "PRRT_kwDOacme")
		if ref == nil || ref.Code != codeThreadsFailed {
			t.Fatalf("refusal = %+v, want %s", ref, codeThreadsFailed)
		}
	})
}

func conformanceCheckHost(t *testing.T, docs conformanceDocs, row *hostConformance) {
	t.Helper()
	caps := core.CapabilitiesFor(row.provider)
	counts := writeCounts{}
	warnings := []string{}
	for _, scn := range conformanceScenarios() {
		run := runConformance(t, row, scn)
		counts = counts.add(row.observe(t, run))
		warnings = append(warnings, conformanceEnvelopeWarnings(run)...)
		conformanceCheckScenario(t, row, caps, scn, run)
		if scn.name == conformanceCommentScenario {
			conformanceCheckBody(t, row, caps, run)
			conformanceCheckAnchors(t, row, caps, run)
		}
	}
	sent := strings.Join(warnings, "\n")
	conformanceCheckMatrix(t, row, caps, counts, sent, docs)
	conformanceCheckSubmitRow(t, row, caps, docs)
	conformanceCheckPartial(t, row, caps, sent, docs)
	if row.bodyArgv == "" {
		conformanceCheckNoSubmitDoc(t, row, docs)
	}
	conformanceCheckVerdictSum(t, row, caps, counts)
}

type conformanceScenario struct {
	name    string
	approve string
	changes bool
	bind    bool
	force   bool
	dryRun  bool
}

func (scn conformanceScenario) event() string {
	switch {
	case scn.changes:
		return eventRequestChanges
	case scn.approve == approveTrue:
		return eventApprove
	default:
		return eventComment
	}
}

func conformanceScenarios() []conformanceScenario {
	return []conformanceScenario{
		{name: conformanceCommentScenario, approve: approveFalse},
		{name: "request-changes", approve: approveFalse, changes: true, bind: true},
		{name: "approve", approve: approveTrue, bind: true, force: true},
	}
}

type conformanceRun struct {
	response *Response
	refusal  *core.RefusalError
	root     string
	calls    [][]string
	stdin    []string
	bodies   []string
}

func conformanceEnvelopeWarnings(run *conformanceRun) []string {
	if run.refusal != nil {
		return run.refusal.Warnings
	}
	if run.response != nil {
		return run.response.Warnings
	}
	return nil
}

func runConformance(t *testing.T, row *hostConformance, scn conformanceScenario) *conformanceRun {
	t.Helper()
	root := conformanceBundle(t, row.provider)
	cmdr := conformanceCommander(t, row, scn)
	var warnings, human []string
	flags := Flags{
		Approve: scn.approve, RequestChanges: scn.changes, Bind: scn.bind,
		Force: scn.force, DryRun: scn.dryRun,
		ReviewFile: filepath.Join(conformanceBundleDir(root), "review.json"),
	}
	req := postTestReq(cmdr, flags, &warnings, &human)
	req.RepoRoot = root
	if row.env != nil {
		req.Env = maps.Clone(row.env)
	}
	resp, ref := Run(context.Background(), req)
	return &conformanceRun{calls: cmdr.calls, stdin: cmdr.stdin, bodies: cmdr.bodies, root: root, response: resp, refusal: ref}
}

func conformanceBundleDir(root string) string {
	return filepath.Join(root, ".verdict", "state", "7")
}

func conformanceBundle(t *testing.T, provider string) string {
	t.Helper()
	root := t.TempDir()
	dir := conformanceBundleDir(root)
	head, base := conformanceHead, conformanceBase
	pr := `{"state":"OPEN","headRefOid":"` + head + `","baseRefOid":"` + base + `","author":{"login":"alice"},"url":"https://github.com/acme/app/pull/7"}`
	if provider != providerGitHub {
		head, base = gitlabHead, gitlabBase
		web := map[string]string{
			providerGitLab:  "https://gitlab.com/acme/app/-/merge_requests/7",
			providerForgejo: "https://forgejo.invalid/acme/app/pulls/7",
		}[provider]
		pr = `{"provider":"` + provider + `","number":7,"state":"open","author":"alice","head_sha":"` + head +
			`","base_sha":"` + base + `","url":"` + web + `"}`
	}
	for name, body := range map[string]string{
		"PR.json": pr, "full.diff": gitlabTestDiff, "review.json": conformanceReview,
	} {
		if err := writeTestFile(filepath.Join(dir, name), body); err != nil {
			t.Fatal(err)
		}
	}
	seedPostControls(t, dir, base)
	return root
}

func conformanceCommander(t *testing.T, row *hostConformance, scn conformanceScenario) *scriptCommander {
	t.Helper()
	switch row.provider {
	case providerGitHub:
		cmdr := postCommander(t)
		cmdr.out[conformanceGitHubLogin] = scriptResult{stdout: "teammate\n"}
		return cmdr
	case providerGitLab:
		return gitlabCommander(t)
	case providerForgejo:
		return conformanceForgejoCommander(t, row, scn)
	case providerBitbucket:
		return conformanceBitbucketCommander(t, row, scn)
	case providerAzure:
		return conformanceAzureCommander(t)
	default:
		return &scriptCommander{t: t, out: map[string]scriptResult{}}
	}
}

func conformanceForgejoCommander(t *testing.T, row *hostConformance, scn conformanceScenario) *scriptCommander {
	t.Helper()
	return &scriptCommander{t: t, out: map[string]scriptResult{
		conformanceForgejoPull:     {stdout: `{"head":{"sha":"` + gitlabHead + `"}}`},
		conformanceForgejoUser:     {stdout: `{"login":"teammate"}`},
		conformanceForgejoReviews:  forgejoReviewList(1, `[{"id":301,"state":"COMMENT","user":{"login":"alice"}}]`),
		conformanceForgejoComments: {stdout: `[{"id":401,"path":"notes.txt","position":2,"user":{"login":"alice"}}]`},
		conformanceForgejoWrite:    {stdout: conformanceForgejoAnswer(row.hostEvent(scn.event()))},
	}}
}

func conformanceForgejoAnswer(state string) string {
	return "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n\r\n" +
		`{"id":901,"state":"` + state + `","commit_id":"` + gitlabHead + `",` +
		`"submitted_at":"2026-11-02T12:00:00Z","html_url":"https://forgejo.invalid/acme/app/pulls/7#issuecomment-901"}` +
		"\n"
}

func conformanceBitbucketCommander(t *testing.T, _ *hostConformance, _ conformanceScenario) *scriptCommander {
	t.Helper()
	return &scriptCommander{t: t, out: map[string]scriptResult{
		conformanceBitbucketPull: {stdout: `{"source":{"commit":{"hash":"` + gitlabHead + `"}},` +
			`"links":{"html":{"href":"https://bitbucket.org/acme/app/pullrequests/7"}}}`},
		conformanceBitbucketUser: {stdout: `{"nickname":"teammate"}`},
		conformanceBitbucketList: {stdout: `{"values":[],"next":null}`},
		conformanceBitbucketWrite: {stdout: "HTTP/1.1 201 Created\r\nContent-Type: application/json\r\n\r\n" +
			`{"id":501,"content":{"raw":"x"},` +
			`"links":{"html":{"href":"https://bitbucket.org/acme/app/pullrequests/7/comments/501"}}}` + "\n"},
		conformanceBitbucketApprove: {stdout: "HTTP/1.1 204 No Content\r\n\r\n"},
	}}
}

func conformanceAzureCommander(t *testing.T) *scriptCommander {
	t.Helper()
	return &scriptCommander{t: t, out: map[string]scriptResult{
		conformanceAzurePull: {stdout: `{"pullRequestId":7,` +
			`"lastMergeSourceCommit":{"commitId":"` + gitlabHead + `"}}`},
		conformanceAzureIdentity: {stdout: `{"authenticatedUser":{"id":"guid-teammate",` +
			`"providerDisplayName":"teammate"}}`},
		conformanceAzureThreads: {stdout: `{"count":0,"value":[]}`},
		conformanceAzureWrite: {stdout: `{"id":501,"publishedDate":"2026-11-02T12:00:00Z",` +
			`"lastUpdatedDate":"2026-11-02T12:00:00Z","comments":[{"id":1,"parentCommentId":0,` +
			`"content":"x","commentType":"text","author":{"id":"guid-teammate",` +
			`"displayName":"teammate","uniqueName":"teammate"}}]}`},
	}}
}

func conformanceTool(provider string) string {
	writer, _, _ := hostFor(provider)
	return writer.tool()
}

type writeCounts struct {
	post    int
	anchors int
	approve int
	changes int
}

func (c writeCounts) add(o writeCounts) writeCounts {
	return writeCounts{
		post: c.post + o.post, anchors: c.anchors + o.anchors, approve: c.approve + o.approve,
		changes: c.changes + o.changes,
	}
}

func (row *hostConformance) observe(t *testing.T, run *conformanceRun) writeCounts {
	t.Helper()
	var counts writeCounts
	for i, call := range run.calls {
		counts = counts.add(row.writeCount(t, run, i, call))
	}
	return counts
}

func (row *hostConformance) writeCount(t *testing.T, run *conformanceRun, i int, call []string) writeCounts {
	t.Helper()
	if row.bodyArgv == "" {
		return writeCounts{post: 1}
	}
	key := routeKey(call)
	if key == row.approveArgv {
		return writeCounts{approve: 1}
	}
	if counts, shared := row.sharedEndpointWrite(t, run, i, key); shared {
		return counts
	}
	switch {
	case key == row.bodyArgv:
		return row.bodyWrite(t, run.stdin[i])
	case row.anchorArgv != "" && key == row.anchorArgv:
		return writeCounts{anchors: 1}
	}
	return writeCounts{}
}

func (row *hostConformance) sharedEndpointWrite(t *testing.T, run *conformanceRun, i int, key string) (writeCounts, bool) {
	t.Helper()
	if key != row.bodyArgv {
		return writeCounts{}, false
	}
	switch row.provider {
	case providerBitbucket:
		return row.bitbucketWrite(t, run.stdin[i]), true
	case providerAzure:
		return row.azureThreadWrite(t, run.bodies[i]), true
	default:
		return writeCounts{}, false
	}
}

func (row *hostConformance) bitbucketWrite(t *testing.T, stdin string) writeCounts {
	t.Helper()
	payload := conformancePayload(t, stdin)
	if _, inline := payload["inline"].(map[string]any); inline {
		return writeCounts{anchors: 1}
	}
	return writeCounts{post: 1}
}

func (row *hostConformance) azureThreadWrite(t *testing.T, body string) writeCounts {
	t.Helper()
	payload := conformancePayload(t, body)
	if _, inline := payload["threadContext"].(map[string]any); inline {
		return writeCounts{anchors: 1}
	}
	return writeCounts{post: 1}
}

func (row *hostConformance) bodyWrite(t *testing.T, stdin string) writeCounts {
	t.Helper()
	counts := writeCounts{post: 1}
	payload := conformancePayload(t, stdin)
	if row.anchorArgv == "" {
		counts.anchors = len(jq.Elements(payload["comments"]))
	}
	if row.verbInPayload() {
		switch payload["event"] {
		case row.hostEvent(eventApprove):
			counts.approve = 1
		case row.hostEvent(eventRequestChanges):
			counts.changes = 1
		}
	}
	return counts
}

func (row *hostConformance) hostEvent(event string) string {
	if mapped, ok := row.wireEvent[event]; ok {
		return mapped
	}
	return event
}

func conformancePayload(t *testing.T, raw string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("posted body is not one JSON object: %v\n%s", err, raw)
	}
	return doc
}

func conformanceMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func conformanceCheckScenario(t *testing.T, row *hostConformance, caps core.HostCapabilities, scn conformanceScenario, run *conformanceRun) {
	t.Helper()
	if !caps.Post {
		conformanceCheckRefusal(t, row, scn, run)
		return
	}
	if run.refusal != nil {
		t.Fatalf("%s: %s scenario refused: %s: %s", row.provider, scn.name, run.refusal.Code, run.refusal.Message)
	}
	for _, call := range run.calls {
		if call[0] != conformanceTool(row.provider) {
			t.Errorf("%s: %s scenario spawned %q, want %s only",
				row.provider, scn.name, strings.Join(call, " "), conformanceTool(row.provider))
		}
	}
}

func conformanceCheckRefusal(t *testing.T, row *hostConformance, scn conformanceScenario, run *conformanceRun) {
	t.Helper()
	if run.refusal == nil {
		t.Fatalf("%s: %s scenario posted on a host with no submit path (%q)", row.provider, scn.name, run.calls)
	}
	if run.refusal.Code != "provider-unimplemented" {
		t.Errorf("%s: refusal code = %q, want provider-unimplemented", row.provider, run.refusal.Code)
	}
	if !strings.Contains(run.refusal.Message, row.provider) || !strings.Contains(run.refusal.Message, "not implemented") {
		t.Errorf("%s: refusal %q does not name the host and the gap", row.provider, run.refusal.Message)
	}
	if len(run.calls) != 0 {
		t.Errorf("%s: %s scenario fired %d call(s) before refusing: %q", row.provider, scn.name, len(run.calls), run.calls)
	}
}

func conformanceCheckMatrix(t *testing.T, row *hostConformance, caps core.HostCapabilities, counts writeCounts, sent string, docs conformanceDocs) {
	t.Helper()
	for _, column := range conformanceColumns {
		conformanceCheckColumn(t, row, caps, counts, column, sent, docs)
	}
}

func conformanceCheckColumn(t *testing.T, row *hostConformance, caps core.HostCapabilities, counts writeCounts, column, sent string, docs conformanceDocs) {
	t.Helper()
	advertised := advertisedCapability(t, caps, column)
	fired := capabilityWrites(t, counts, column)
	switch {
	case advertised && fired == 0:
		t.Errorf("%s advertises %s=true but the submit path never fired the write that carries it (%s)",
			row.provider, column, row.carriedBy(column))
	case !advertised && fired > 0:
		t.Errorf("%s advertises %s=false but the submit path fired %d write(s) for it (%s) — the table lies",
			row.provider, column, fired, row.carriedBy(column))
	}
	if slices.Contains(conformanceSubmitColumns, column) {
		conformanceCheckGap(t, row, caps, column, sent, docs)
	}
}

func conformanceCheckGap(t *testing.T, row *hostConformance, caps core.HostCapabilities, column, sent string, docs conformanceDocs) {
	t.Helper()
	if advertisedCapability(t, caps, column) {
		if phrase, promised := row.gaps[column]; promised {
			t.Errorf("%s advertises %s=true but its row still documents the gap %q — the docs and the table disagree",
				row.provider, column, phrase)
		}
		return
	}
	conformanceCheckMissing(t, row, caps, column, sent, docs)
}

func conformanceCheckMissing(t *testing.T, row *hostConformance, caps core.HostCapabilities, column, sent string, docs conformanceDocs) {
	t.Helper()
	if row.bodyArgv == "" {
		if got, want := reasonFor(caps, column), reasonFor(caps, conformancePost); got != want {
			t.Errorf("%s: %s reason = %q, want the row's one cause %q", row.provider, column, got, want)
		}
		return
	}
	phrase, promised := row.gaps[column]
	if !promised {
		t.Errorf("%s advertises %s=false and the submit path agrees, but docs/manual.md promises nothing for it on this host",
			row.provider, column)
		return
	}
	conformanceCheckPhrase(t, row, caps, column, phrase, sent, docs)
}

func conformanceCheckPhrase(t *testing.T, row *hostConformance, caps core.HostCapabilities, column, phrase, sent string, docs conformanceDocs) {
	t.Helper()
	reason := reasonFor(caps, column)
	documented, ok := docs.codes[reason]
	if !ok {
		t.Errorf("%s: %s reason %q is not a published code", row.provider, column, reason)
		return
	}
	if !strings.Contains(documented, phrase) {
		t.Errorf("%s: docs/manual.md %q row reads %q, which does not promise %q", row.provider, reason, documented, phrase)
	}
	if !strings.Contains(sent, phrase) {
		t.Errorf("%s: advertises %s=false but no message told the operator %q (warnings: %q)", row.provider, column, phrase, sent)
	}
}

func conformanceCheckSubmitRow(t *testing.T, row *hostConformance, caps core.HostCapabilities, docs conformanceDocs) {
	t.Helper()
	if row.bodyArgv == "" {
		return
	}
	cell, ok := docs.submit[row.provider]
	if !ok {
		t.Errorf("docs/manual.md lost the submit row for %s", row.provider)
		return
	}
	conformanceCheckSubmitCell(t, row, cell, missingSubmitColumns(t, caps))
}

func conformanceCheckSubmitCell(t *testing.T, row *hostConformance, cell string, missing []string) {
	t.Helper()
	if len(missing) == 0 {
		if strings.TrimSpace(cell) != "—" {
			t.Errorf("%s carries all four submit capabilities but its submit row claims gaps: %q", row.provider, cell)
		}
		return
	}
	for _, column := range missing {
		if !strings.Contains(cell, column) {
			t.Errorf("%s advertises %s=false but its submit row does not name it: %q", row.provider, column, cell)
		}
	}
}

func conformanceCheckNoSubmitDoc(t *testing.T, row *hostConformance, docs conformanceDocs) {
	t.Helper()
	cell, ok := docs.providers[row.provider]
	if !ok {
		t.Errorf("docs/manual.md lost the §Providers row for %s", row.provider)
		return
	}
	if !strings.Contains(cell, row.noSubmitDoc) {
		t.Errorf("%s: docs/manual.md §Providers Gaps cell reads %q, which does not promise %q",
			row.provider, cell, row.noSubmitDoc)
	}
}

func conformanceCheckPartial(t *testing.T, row *hostConformance, caps core.HostCapabilities, sent string, docs conformanceDocs) {
	t.Helper()
	for _, column := range conformanceSubmitColumns {
		if concept, documented := row.partial[column]; documented {
			conformanceCheckPartialColumn(t, row, caps, column, concept, sent, docs.partialSurface(row))
		}
	}
}

func (d conformanceDocs) partialSurface(row *hostConformance) string {
	cell := d.submit[row.provider]
	if strings.TrimSpace(cell) == "—" {
		return d.prose
	}
	return cell
}

func conformanceCheckPartialColumn(t *testing.T, row *hostConformance, caps core.HostCapabilities, column, concept, sent, cell string) {
	t.Helper()
	if !advertisedCapability(t, caps, column) {
		t.Errorf("%s documents a partial %s loss, but the table says the host does not carry it at all",
			row.provider, column)
		return
	}
	if !strings.Contains(cell, concept) {
		t.Errorf("%s: docs/manual.md submit row reads %q, which does not promise the %s loss", row.provider, cell, concept)
	}
	if !strings.Contains(sent, concept) {
		t.Errorf("%s: the manual promises a %s loss but no message named it (warnings: %q)", row.provider, concept, sent)
	}
}

func conformanceCheckVerdictSum(t *testing.T, row *hostConformance, caps core.HostCapabilities, counts writeCounts) {
	t.Helper()
	if want := caps.Approve && caps.RequestChanges; caps.ReviewVerdicts != want {
		t.Errorf("%s: review_verdicts = %v, want approve && request_changes = %v",
			row.provider, caps.ReviewVerdicts, want)
	}
	if wrote := counts.approve > 0 && counts.changes > 0; caps.ReviewVerdicts != wrote {
		t.Errorf("%s: review_verdicts = %v but the submit path wrote approve=%d request-changes=%d",
			row.provider, caps.ReviewVerdicts, counts.approve, counts.changes)
	}
}

func conformanceCheckBody(t *testing.T, row *hostConformance, caps core.HostCapabilities, run *conformanceRun) {
	t.Helper()
	if !caps.Post {
		return
	}
	payloads := row.bodyPayloads(t, run)
	if len(payloads) != 1 {
		t.Fatalf("%s: body writes = %d, want the review's one", row.provider, len(payloads))
	}
	body := jq.StrOf(payloads[0]["body"])
	for _, want := range []string{"Looks good", "<!-- verdict-review payload="} {
		conformanceCheckContains(t, row.provider, "the posted body", body, want)
	}
	if row.verbInPayload() {
		if got := jq.StrOf(payloads[0]["commit_id"]); got != row.head() {
			t.Errorf("%s: posted commit_id = %q, want the reviewed head %s", row.provider, got, row.head())
		}
	}
}

func (row *hostConformance) bodyPayloads(t *testing.T, run *conformanceRun) []map[string]any {
	t.Helper()
	if row.provider == providerBitbucket {
		return row.bitbucketBodyPayloads(t, run)
	}
	if row.provider == providerAzure {
		return row.azureBodyPayloads(t, run)
	}
	var out []map[string]any
	for i, call := range run.calls {
		if row.bodyArgv != "" && routeKey(call) == row.bodyArgv {
			out = append(out, conformancePayload(t, run.stdin[i]))
		}
	}
	return out
}

func (row *hostConformance) bitbucketBodyPayloads(t *testing.T, run *conformanceRun) []map[string]any {
	t.Helper()
	var out []map[string]any
	for i, call := range run.calls {
		if routeKey(call) != row.bodyArgv {
			continue
		}
		if body, isBody := conformanceBitbucketBody(t, run.stdin[i]); isBody {
			out = append(out, body)
		}
	}
	return out
}

func conformanceBitbucketBody(t *testing.T, stdin string) (map[string]any, bool) {
	t.Helper()
	payload := conformancePayload(t, stdin)
	if _, inline := payload["inline"].(map[string]any); inline {
		return nil, false
	}
	content, ok := payload["content"].(map[string]any)
	if !ok || content == nil {
		return map[string]any{fieldBody: ""}, true
	}
	return map[string]any{fieldBody: jq.StrOf(content["raw"])}, true
}

func (row *hostConformance) azureBodyPayloads(t *testing.T, run *conformanceRun) []map[string]any {
	t.Helper()
	var out []map[string]any
	for i, call := range run.calls {
		if routeKey(call) != row.bodyArgv {
			continue
		}
		payload := conformancePayload(t, run.bodies[i])
		if _, inline := payload["threadContext"].(map[string]any); inline {
			continue
		}
		out = append(out, map[string]any{fieldBody: conformanceAzureThreadContent(payload)})
	}
	return out
}

func conformanceAzureThreadContent(payload map[string]any) string {
	comments := jq.Elements(payload[fieldComments])
	if len(comments) == 0 {
		return ""
	}
	return jq.StrOf(conformanceMap(comments[0])["content"])
}

func (row *hostConformance) verbInPayload() bool {
	return row.approveArgv == "" && row.provider != providerAzure
}

func (row *hostConformance) head() string {
	if row.provider == providerGitHub {
		return conformanceHead
	}
	return gitlabHead
}

type anchoredFinding struct {
	path  string
	head  string
	line  int
	start int
}

func conformanceCheckAnchors(t *testing.T, row *hostConformance, caps core.HostCapabilities, run *conformanceRun) {
	t.Helper()
	findings := row.anchoredFindings(t, run)
	if !caps.InlineAnchors {
		if len(findings) > 0 {
			t.Errorf("%s advertises inline_anchors=false but sent %d anchored finding(s)", row.provider, len(findings))
		}
		return
	}
	if len(findings) != 1 {
		t.Fatalf("%s: anchored findings = %d, want the review's one finding", row.provider, len(findings))
	}
	conformanceCheckAnchor(t, row, findings[0])
}

func conformanceCheckAnchor(t *testing.T, row *hostConformance, got anchoredFinding) {
	t.Helper()
	if got.path != conformancePath || got.line != conformanceLine {
		t.Errorf("%s: anchored at %s:%d, want %s:%d", row.provider, got.path, got.line, conformancePath, conformanceLine)
	}
	if row.anchorArgv != "" && got.head != row.head() {
		t.Errorf("%s: position head_sha = %q, want the reviewed head %s", row.provider, got.head, row.head())
	}
	_, flattened := row.partial[conformanceInlineAnchors]
	switch {
	case flattened && got.start != 0:
		t.Errorf("%s: the anchor kept start_line=%d, but its row documents flattening it", row.provider, got.start)
	case !flattened && got.start != conformanceStartLine:
		t.Errorf("%s: anchor start_line = %d, want the review's multi-line anchor kept (%d)",
			row.provider, got.start, conformanceStartLine)
	}
}

func (row *hostConformance) anchoredFindings(t *testing.T, run *conformanceRun) []anchoredFinding {
	t.Helper()
	var out []anchoredFinding
	for i, call := range run.calls {
		key := routeKey(call)
		switch {
		case row.verbInPayload() && row.bodyArgv != "" && key == row.bodyArgv:
			out = append(out, conformanceReviewComments(t, run.stdin[i], row.lineField)...)
		case row.provider == providerBitbucket && key == row.bodyArgv:
			out = append(out, conformanceBitbucketAnchor(t, run.stdin[i])...)
		case row.provider == providerAzure && key == row.bodyArgv:
			out = append(out, conformanceAzureAnchor(t, run.bodies[i])...)
		case row.anchorArgv != "" && key == row.anchorArgv:
			out = append(out, conformanceDiscussionAnchor(t, run.stdin[i]))
		}
	}
	return out
}

func conformanceBitbucketAnchor(t *testing.T, stdin string) []anchoredFinding {
	t.Helper()
	payload := conformancePayload(t, stdin)
	inline, ok := payload["inline"].(map[string]any)
	if !ok {
		return nil
	}
	line := conformanceInt(inline["to"])
	if line == 0 {
		line = conformanceInt(inline["from"])
	}
	return []anchoredFinding{{
		path: jq.StrOf(inline["path"]), head: "",
		line: line, start: 0,
	}}
}

// Azure's thread path carries the leading slash the API requires.
func conformanceAzureAnchor(t *testing.T, body string) []anchoredFinding {
	t.Helper()
	payload := conformancePayload(t, body)
	ctx, ok := payload["threadContext"].(map[string]any)
	if !ok {
		return nil
	}
	start, ok := ctx["rightFileStart"].(map[string]any)
	if !ok {
		start = conformanceMap(ctx["leftFileStart"])
	}
	return []anchoredFinding{{
		path: strings.TrimPrefix(jq.StrOf(ctx["filePath"]), "/"), head: "",
		line: conformanceInt(start["line"]), start: 0,
	}}
}

func conformanceReviewComments(t *testing.T, stdin, lineField string) []anchoredFinding {
	t.Helper()
	if lineField == "" {
		lineField = "line"
	}
	var out []anchoredFinding
	for _, c := range jq.Elements(conformancePayload(t, stdin)["comments"]) {
		comment := conformanceMap(c)
		out = append(out, anchoredFinding{
			path: jq.StrOf(comment["path"]), line: conformanceInt(comment[lineField]),
			start: conformanceInt(comment["start_line"]),
		})
	}
	return out
}

func conformanceDiscussionAnchor(t *testing.T, stdin string) anchoredFinding {
	t.Helper()
	pos := conformanceMap(conformancePayload(t, stdin)["position"])
	return anchoredFinding{
		path: jq.StrOf(pos["new_path"]), head: jq.StrOf(pos["head_sha"]),
		line: conformanceInt(pos["new_line"]), start: conformanceInt(pos["start_line"]),
	}
}

func conformanceInt(v any) int {
	if n, ok := jq.IntOf(v); ok {
		return n
	}
	return 0
}

func advertisedCapability(t *testing.T, caps core.HostCapabilities, column string) bool {
	t.Helper()
	switch column {
	case "fetch":
		return caps.Fetch
	case conformancePost:
		return caps.Post
	case conformanceInlineAnchors:
		return caps.InlineAnchors
	case conformanceApprove:
		return caps.Approve
	case conformanceRequestChanges:
		return caps.RequestChanges
	case conformanceThreadResolution:
		return caps.ThreadResolution
	default:
		t.Fatalf("unknown capability column %q", column)
		return false
	}
}

func capabilityWrites(t *testing.T, counts writeCounts, column string) int {
	t.Helper()
	switch column {
	case conformancePost:
		return counts.post
	case conformanceInlineAnchors:
		return counts.anchors
	case conformanceApprove:
		return counts.approve
	case conformanceRequestChanges:
		return counts.changes
	default:
		t.Fatalf("unknown capability column %q", column)
		return 0
	}
}

func missingSubmitColumns(t *testing.T, caps core.HostCapabilities) []string {
	t.Helper()
	var out []string
	for _, column := range conformanceSubmitColumns {
		if !advertisedCapability(t, caps, column) {
			out = append(out, column)
		}
	}
	return out
}

func reasonFor(caps core.HostCapabilities, column string) string {
	for _, gap := range caps.Unsupported() {
		if gap.Capability == column {
			return gap.Reason
		}
	}
	return ""
}

type conformanceHints struct {
	post    string
	anchors string
	approve string
	changes string
}

func (row *hostConformance) carriedBy(column string) string {
	hints := row.hints()
	switch column {
	case conformancePost:
		return hints.post
	case conformanceInlineAnchors:
		return hints.anchors
	case conformanceApprove:
		return hints.approve
	case conformanceRequestChanges:
		return hints.changes
	default:
		return "unknown capability column " + column
	}
}

func (row *hostConformance) hints() conformanceHints {
	body := conformanceArgvText(row.bodyArgv)
	anchor := conformanceArgvText(row.anchorArgv)
	approve := conformanceArgvText(row.approveArgv)
	return conformanceHints{
		post:    conformanceEither(body == "", "this host has no submit path", "the "+body+" call"),
		anchors: conformanceEither(anchor != "", "the "+anchor+" call", "the "+body+" payload's comments"),
		approve: conformanceEither(approve != "", "the "+approve+" call", "the "+body+" payload's APPROVE event"),
		changes: conformanceEither(approve != "", "this host has no review-event write to carry it",
			"the "+body+" payload's REQUEST_CHANGES event"),
	}
}

func conformanceEither(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}

func conformanceArgvText(argv string) string {
	return strings.ReplaceAll(argv, conformanceArgvSep, " ")
}

func TestConformanceReasonCodes(t *testing.T) {
	t.Parallel()
	docs := conformanceManual(t)
	emitted := conformanceEmittedReasons(t, docs)
	for _, code := range slices.Sorted(maps.Keys(docs.codes)) {
		conformanceCheckCode(t, code, emitted[code])
	}
	conformanceCheckThreadProse(t, docs)
}

func conformanceCheckCode(t *testing.T, code string, emitSites []string) {
	t.Helper()
	if len(emitSites) > 0 {
		return
	}
	reserved, ok := reservedReasons[code]
	if !ok {
		t.Errorf("docs/manual.md publishes %q but no host emits it and it is not reserved", code)
		return
	}
	conformanceCheckReserved(t, code, reserved)
}

type reservedCode struct {
	capability string
	caps       core.HostCapabilities
}

var reservedReasons = map[string]reservedCode{
	"no-inline-anchors": {
		caps:       core.HostCapabilities{Provider: "anchors-only", Fetch: true, Post: true, Approve: true, RequestChanges: true},
		capability: conformanceInlineAnchors,
	},
}

func conformanceCheckReserved(t *testing.T, code string, reserved reservedCode) {
	t.Helper()
	for _, gap := range reserved.caps.Unsupported() {
		if gap.Reason == code && gap.Capability == reserved.capability {
			return
		}
	}
	t.Errorf("reserved code %q is not reachable: %s reports %v", code, reserved.caps.Provider, reserved.caps.Unsupported())
}

func conformanceEmittedReasons(t *testing.T, docs conformanceDocs) map[string][]string {
	t.Helper()
	emitted := map[string][]string{}
	for _, provider := range append(conformanceProviders(), "codeberg") {
		conformanceEmitHost(t, docs, provider, emitted)
	}
	return emitted
}

func conformanceEmitHost(t *testing.T, docs conformanceDocs, provider string, emitted map[string][]string) {
	t.Helper()
	caps := core.CapabilitiesFor(provider)
	for _, gap := range caps.Unsupported() {
		if advertisedCapability(t, caps, gap.Capability) {
			t.Errorf("%s: reason %q sits beside a capability that reads true", provider, gap.Reason)
		}
		if _, ok := docs.codes[gap.Reason]; !ok {
			t.Errorf("%s: %s reason %q is not a code docs/manual.md publishes", provider, gap.Capability, gap.Reason)
		}
		emitted[gap.Reason] = append(emitted[gap.Reason], provider+"/"+gap.Capability)
	}
	conformanceEmitReactions(t, docs, caps, emitted)
}

func conformanceEmitReactions(t *testing.T, docs conformanceDocs, caps core.HostCapabilities, emitted map[string][]string) {
	t.Helper()
	reason := caps.ReactionsReason()
	if reason == "" {
		return
	}
	if _, ok := docs.codes[reason]; !ok {
		t.Errorf("%s: reactions reason %q is not a code docs/manual.md publishes", caps.Provider, reason)
	}
	emitted[reason] = append(emitted[reason], caps.Provider+"/reactions")
}

func conformanceCheckThreadProse(t *testing.T, docs conformanceDocs) {
	t.Helper()
	if !strings.Contains(docs.prose, "threads resolve") {
		t.Error("docs/manual.md no longer names the threads resolve mutation in the Providers prose")
	}
	if !strings.Contains(docs.prose, "no documented resolve endpoint") {
		t.Error("docs/manual.md no longer says Forgejo has no documented resolve endpoint")
	}
}

func conformanceProviders() []string {
	providers := make([]string, 0, len(conformanceRows()))
	for _, row := range conformanceRows() {
		providers = append(providers, row.provider)
	}
	return providers
}

type conformanceDocs struct {
	codes     map[string]string
	providers map[string]string
	submit    map[string]string
	prose     string
}

func (d conformanceDocs) add(cells []string) {
	name := strings.Trim(cells[0], "`")
	switch len(cells) {
	case 2:
		d.codes[name] = cells[1]
	case 3:
		d.submit[name] = cells[2]
	case 4:
		d.providers[name] = cells[3]
	}
}

func conformanceManual(t *testing.T) conformanceDocs {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(conformanceModuleRoot(t), "docs", "manual.md"))
	if err != nil {
		t.Fatalf("read docs/manual.md: %v", err)
	}
	prose, ok := conformanceSection(string(raw), "## Providers (non-GitHub hosts)")
	if !ok {
		t.Fatal("docs/manual.md lost the Providers section")
	}
	docs := conformanceDocs{
		prose: prose, codes: map[string]string{}, providers: map[string]string{}, submit: map[string]string{},
	}
	for _, cells := range conformanceTableRows(prose) {
		docs.add(cells)
	}
	return docs
}

func conformanceSection(manual, heading string) (string, bool) {
	lines := strings.Split(manual, "\n")
	start := slices.Index(lines, heading)
	if start < 0 {
		return "", false
	}
	end := start + 1
	for end < len(lines) && !strings.HasPrefix(lines[end], "## ") {
		end++
	}
	return strings.Join(lines[start+1:end], "\n"), true
}

func conformanceTableRows(s string) [][]string {
	var rows [][]string
	for line := range strings.SplitSeq(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(trimmed, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if !conformanceBackticked(cells[0]) {
			continue
		}
		rows = append(rows, cells)
	}
	return rows
}

func conformanceBackticked(cell string) bool {
	return len(cell) > 2 && strings.HasPrefix(cell, "`") && strings.HasSuffix(cell, "`")
}

func conformanceModuleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, serr := os.Stat(filepath.Join(dir, "go.mod")); serr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test working directory")
		}
		dir = parent
	}
}

func TestConformanceDryRunBytes(t *testing.T) {
	for _, row := range conformanceRows() {
		t.Run(row.provider, func(t *testing.T) {
			t.Parallel()
			conformanceCheckDryRun(t, row)
		})
	}
}

func conformanceCheckDryRun(t *testing.T, row *hostConformance) {
	t.Helper()
	caps := core.CapabilitiesFor(row.provider)
	scn := conformanceScenario{name: "request-changes", approve: approveFalse, changes: true, bind: true, dryRun: true}
	run := runConformance(t, row, scn)
	conformanceCheckScenario(t, row, caps, scn, run)
	if counts := row.observe(t, run); counts != (writeCounts{}) {
		t.Errorf("%s: dry run wrote %+v, want nothing", row.provider, counts)
	}
	if !caps.Post {
		return
	}
	conformanceCheckDryRunBytes(t, row, caps, run)
}

func conformanceCheckDryRunBytes(t *testing.T, row *hostConformance, caps core.HostCapabilities, run *conformanceRun) {
	t.Helper()
	bytes := conformanceEnvelopeBytes(t, run.response)
	for _, want := range []string{`"dry_run": true`, `"event": "` + eventRequestChanges + `"`} {
		conformanceCheckContains(t, row.provider, "--dry-run bytes", bytes, want)
	}
	for _, phrase := range conformanceGapPhrases() {
		want := !caps.RequestChanges && row.gaps[conformanceRequestChanges] == phrase
		if got := strings.Contains(bytes, phrase); got != want {
			t.Errorf("%s: --dry-run bytes carry the degradation %q = %v, want %v:\n%s",
				row.provider, phrase, got, want, bytes)
		}
	}
}

func conformanceCheckContains(t *testing.T, provider, surface, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("%s: %s miss %s:\n%s", provider, surface, want, got)
	}
}

func TestConformanceReceiptRecord(t *testing.T) {
	t.Parallel()
	row := conformanceRow(t, providerGitLab)
	run := runConformance(t, row, conformanceScenario{name: "request-changes", approve: approveFalse, changes: true, bind: true})
	if run.refusal != nil {
		t.Fatalf("Run refusal: %s: %s", run.refusal.Code, run.refusal.Message)
	}
	if got := run.response.Data.Event; got != eventRequestChanges {
		t.Errorf("envelope event = %q, want %s (verdict's own record of the request)", got, eventRequestChanges)
	}
	raw, receipt := conformanceReceipt(t, run.root)
	review := conformanceMap(receipt["review"])
	if got := jq.StrOf(review["state"]); got != "commented" {
		t.Errorf("receipt review.state = %q, want the state the host accepted (commented)", got)
	}
	for _, want := range []string{conformanceRequestChanges, "no-request-changes-event"} {
		conformanceCheckContains(t, row.provider, "post.json", raw, want)
	}
}

func TestConformanceReceiptWithheld(t *testing.T) {
	t.Parallel()
	row := conformanceRow(t, providerGitLab)
	degraded := runConformance(t, row, conformanceScenario{name: "request-changes", approve: approveFalse, changes: true, bind: true})
	if degraded.refusal != nil {
		t.Fatalf("Run refusal: %s: %s", degraded.refusal.Code, degraded.refusal.Message)
	}
	_, degradedReceipt := conformanceReceipt(t, degraded.root)
	conformanceCheckWithheld(t, degradedReceipt, eventRequestChanges)
	if got := conformanceMap(degradedReceipt["review"])["state"]; jq.StrOf(got) != "commented" {
		t.Fatalf("degraded review.state = %v, want the state the host accepted (commented)", got)
	}

	plain := runConformance(t, row, conformanceScenario{name: conformanceCommentScenario, approve: approveFalse})
	if plain.refusal != nil {
		t.Fatalf("Run refusal: %s: %s", plain.refusal.Code, plain.refusal.Message)
	}
	raw, plainReceipt := conformanceReceipt(t, plain.root)
	if _, present := plainReceipt["withheld"]; present {
		t.Errorf("%s: a plain comment records withheld: %s", row.provider, raw)
	}
	if got := conformanceMap(plainReceipt["review"])["state"]; jq.StrOf(got) != "commented" {
		t.Fatalf("plain review.state = %v, want commented", got)
	}
}

func conformanceCheckWithheld(t *testing.T, receipt map[string]any, requested string) {
	t.Helper()
	entries := jq.Elements(receipt["withheld"])
	if len(entries) != 1 {
		t.Fatalf("withheld = %v, want the one capability this host withheld", receipt["withheld"])
	}
	entry := conformanceMap(entries[0])
	for _, field := range []struct {
		key  string
		want string
	}{
		{key: "capability", want: conformanceRequestChanges},
		{key: "reason", want: "no-request-changes-event"},
		{key: "requested_event", want: requested},
	} {
		if got := jq.StrOf(entry[field.key]); got != field.want {
			t.Errorf("withheld %s = %q, want %q", field.key, got, field.want)
		}
	}
}

func conformanceReceipt(t *testing.T, root string) (string, map[string]any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(conformanceBundleDir(root), "post.json"))
	if err != nil {
		t.Fatalf("read post.json: %v", err)
	}
	var receipt map[string]any
	if uerr := json.Unmarshal(raw, &receipt); uerr != nil {
		t.Fatalf("post.json is not one JSON object: %v", uerr)
	}
	return string(raw), receipt
}

func conformanceRow(t *testing.T, provider string) *hostConformance {
	t.Helper()
	for _, row := range conformanceRows() {
		if row.provider == provider {
			return row
		}
	}
	t.Fatalf("no conformance row for %s", provider)
	return nil
}

func conformanceGapPhrases() []string {
	var phrases []string
	for _, row := range conformanceRows() {
		for _, phrase := range row.gaps {
			if !slices.Contains(phrases, phrase) {
				phrases = append(phrases, phrase)
			}
		}
	}
	slices.Sort(phrases)
	return phrases
}

func conformanceEnvelopeBytes(t *testing.T, resp *Response) string {
	t.Helper()
	return jq.PrettyOrdered(RenderPostEnvelope(resp))
}
