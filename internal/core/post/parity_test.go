// The parity harness drives one thread story through every gate on every host
// that has gates, so two verbs cannot disagree about the same pull request. A
// host that turns a gate on adds its fixtures under testdata/hostparity and its
// routes below.
package postcore_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	calibratecore "github.com/stainless-code/verdict/internal/core/calibrate"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	readycore "github.com/stainless-code/verdict/internal/core/ready"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	parityRepo    = "acme/app"
	parityPR      = "7"
	parityHead    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	parityNewHead = "cccccccccccccccccccccccccccccccccccccccc"
	parityBody    = "A description that is long enough to pass the thin check easily here."
)

type parityFinding struct {
	ID      string `json:"id"`
	Sig     string `json:"sig"`
	Outcome string `json:"outcome"`
}

type parityStory struct {
	OpenIDs     []string        `json:"open_ids"`
	ResolvedIDs []string        `json:"resolved_ids"`
	Changed     []string        `json:"changed"`
	Findings    []parityFinding `json:"findings"`
	Open        int             `json:"open"`
	Unreadable  int             `json:"unreadable"`
}

// parityRoutes answers exact argv lines. Anything else is a failed read, so a
// verb that asks differently fails the harness.
type parityRoutes map[string]core.Result

type parityHost struct {
	t      *testing.T
	routes parityRoutes
	// endless answers a thread walk that never reaches a last page.
	endless func(line string) (core.Result, bool)
	calls   []string
}

func (h *parityHost) LookPath(string) error { return nil }

func (h *parityHost) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	line := strings.Join(cmd.Argv, " ")
	h.calls = append(h.calls, line)
	if h.endless != nil {
		if res, ok := h.endless(line); ok {
			return res, nil
		}
	}
	if res, ok := h.routes[line]; ok {
		return res, nil
	}
	h.t.Logf("unrouted: %s", line)
	return core.Result{Stderr: "unrouted", ExitCode: 1}, nil
}

// parityWire is one host's own shapes: its fixtures as routes, and the key its
// pr-wait rows keep a thread's resolution under.
type parityWire struct {
	routes func(t *testing.T, story *parityStory) parityRoutes
	// threadPages names the routes a failed or short thread read hits.
	threadPages func() []string
	// forge rewrites the fixtures so another account with the same display
	// name wrote every marked root.
	forge func(stdout string) string
	// endless is set on a host whose pages verdict walks itself.
	endless func(line string) (core.Result, bool)
	// unsignalled are last pages that do not say they are the last one.
	unsignalled map[string]string
	// ids maps a story id onto the host's own, for a host whose ids are numbers.
	ids map[string]string
	// readable rewrites the thread pages so the node whose resolution cannot be
	// read reads as open. It is set on a host whose pr-wait refuses an
	// unreadable resolution instead of carrying it through.
	readable func(stdout string) string
	// signalPage names the route whose answer carries the paging signal, when
	// that is not the last thread page.
	signalPage  func() string
	resolvedKey string
	// ci names the route ready's CI read hits.
	ci string
}

var parityWires = map[string]parityWire{
	"forgejo": {
		routes: forgejoParity, resolvedKey: "resolved", threadPages: forgejoThreadPages, signalPage: forgejoSignalPage,
		ci:  forgejoRead + "-i " + forgejoRepo + "/commits/" + parityNewHead + "/status?limit=50&page=1",
		ids: map[string]string{"A": "101", "B": "102", "C": "103", "D": "105", "G": "108"},
		// Every comment of the story is on one of these two reviews. Forgejo
		// logins are unique, so the forgery is another account's comment.
		forge: func(stdout string) string {
			return strings.ReplaceAll(stdout, `"login": "verdict-bot"`, `"login": "mallory"`)
		},
		unsignalled: map[string]string{
			"no paging signal":         "HTTP/2 200 \r\n\r\n[]",
			"unreadable paging signal": "HTTP/2 200 \r\nX-Total-Count: many\r\n\r\n[]",
			"a refusal behind a proxy": "HTTP/1.1 200 Connection established\r\n\r\nHTTP/2 403 \r\nX-Total-Count: 2\r\n\r\n[]",
		},
		readable: func(stdout string) string { return strings.ReplaceAll(stdout, `"resolver": "yes"`, `"resolver": null`) },
	},
	"github": {
		routes: githubParity, resolvedKey: "isResolved", threadPages: githubThreadPages,
		ci: "gh pr checks 7 --repo acme/app --json bucket,name,state", endless: endlessGitHub(),
		unsignalled: map[string]string{
			"no paging signal":         githubLastPage(``),
			"unreadable paging signal": githubLastPage(`"pageInfo":{"hasNextPage":"true"},`),
			"next page with no cursor": githubLastPage(`"pageInfo":{"hasNextPage":true},`),
		},
		forge: func(stdout string) string {
			return strings.ReplaceAll(stdout, `"viewerDidAuthor": true`, `"viewerDidAuthor": false`)
		},
	},
	"gitlab": {
		routes: gitlabParity, resolvedKey: "resolved", threadPages: gitlabThreadPages,
		ci: gitlabMR + "/pipelines?per_page=100 --paginate",
		forge: func(stdout string) string {
			return strings.ReplaceAll(stdout, `"username": "verdict-bot"`, `"username": "mallory"`)
		},
	},
	"azure": {
		routes: azureParity, resolvedKey: "resolved", threadPages: azureThreadPages, ci: azureEvaluationsLine(),
		ids: map[string]string{"A": "101", "B": "102", "C": "103", "D": "104", "G": "107"},
		unsignalled: map[string]string{
			"count that is not the rows": `{"count":9,"value":[{"id":109,"status":"active","threadContext":{"filePath":"/a.go"},` +
				`"comments":[{"id":1,"content":"x"}]}]}`,
			"no list": `{"count":0}`,
		},
		// Another account carries the same display name; only the id tells them apart.
		forge: func(stdout string) string {
			return strings.ReplaceAll(stdout, `"id": "u-bot"`, `"id": "u-mallory"`)
		},
		// The fixture's one unreadable node carries a status Azure does not define.
		readable: func(stdout string) string {
			return strings.ReplaceAll(stdout, `"status": "weird"`, `"status": "active"`)
		},
	},
	"bitbucket": {
		routes: bitbucketParity, resolvedKey: "resolved", threadPages: bitbucketThreadPages,
		ci: bitbucketFollow + bitbucketAPI + "/statuses?pagelen=100", endless: endlessBitbucket(),
		ids: map[string]string{"A": "101", "B": "102", "C": "103", "D": "105", "G": "108"},
		unsignalled: map[string]string{
			"unreadable paging signal": bitbucketLastPage(`"next":7`),
			"empty paging signal":      bitbucketLastPage(`"next":""`),
			"rows that are no comment": `{"values":[null]}`,
			"no rows":                  `{"pagelen":100}`,
		},
		// Another account carries the same nickname; only the uuid tells them apart.
		forge: func(stdout string) string { return strings.ReplaceAll(stdout, "{u-bot}", "{u-mallory}") },
		// The fixture's one unreadable node writes its resolution as false.
		readable: func(stdout string) string {
			return strings.ReplaceAll(stdout, `"resolution": false`, `"resolution": null`)
		},
	},
}

const (
	azureRead    = "az rest --method get --resource 499b84ac-1321-427f-aa17-267ca6975798 --url "
	azureOrg     = "https://dev.azure.com/acme"
	azureBase    = azureOrg + "/acme/_apis/git/repositories/app/pullRequests/7"
	azureProject = "8d5b0f1e-3a77-4c0e-9d3b-0a1b2c3d4e5f"
)

func azureThreadPages() []string { return []string{azureRead + azureBase + "/threads?api-version=7.1"} }

// azureEvaluationsLine is the policy read ready's CI answer comes from.
func azureEvaluationsLine() string {
	return azureRead + azureOrg + "/acme/_apis/policy/evaluations?artifactId=vstfs%3A%2F%2F%2FCodeReview%2FCodeReviewId%2F" +
		azureProject + "%2F7&$top=100&api-version=7.1-preview.1"
}

func azureParity(t *testing.T, story *parityStory) parityRoutes {
	t.Helper()
	changes := make([]any, 0, len(story.Changed))
	for _, path := range story.Changed {
		changes = append(changes, map[string]any{"item": map[string]any{"path": "/" + path}})
	}
	pull := map[string]any{
		"status": "active", "mergeStatus": "succeeded", "isDraft": false, "description": parityBody,
		"lastMergeSourceCommit": map[string]any{"commitId": parityNewHead},
		"repository":            map[string]any{"project": map[string]any{"id": azureProject}},
		"createdBy":             map[string]any{"id": "u-author"},
	}
	iteration := map[string]any{"id": 2, "sourceRefCommit": map[string]any{"commitId": parityNewHead}}
	return parityRoutes{
		azureThreadPages()[0]:                      {Stdout: fixture(t, "azure/threads.json")},
		azureRead + azureBase + "?api-version=7.1": marshal(t, pull),
		azureRead + azureBase + "/iterations?api-version=7.1": marshal(t, map[string]any{
			"count": 1, "value": []any{iteration},
		}),
		azureRead + azureBase + "/statuses?api-version=7.1":  {Stdout: `{"count":0,"value":[]}`},
		azureRead + azureBase + "/reviewers?api-version=7.1": {Stdout: `{"count":0,"value":[]}`},
		azureEvaluationsLine():                               {Stdout: `{"count":0,"value":[]}`},
		azureRead + azureOrg + "/_apis/connectionData?api-version=7.1-preview.1": {
			Stdout: `{"authenticatedUser":{"id":"u-bot","providerDisplayName":"Verdict",` +
				`"properties":{"Account":{"$value":"verdict-bot@example.invalid"}}}}`,
		},
		azureRead + azureOrg + "/acme/_apis/git/repositories/app/diffs/commits?baseVersion=" + parityHead +
			"&baseVersionType=commit&targetVersion=" + parityNewHead + "&targetVersionType=commit&$top=1000&api-version=7.1": marshal(t,
			map[string]any{"allChangesIncluded": true, "changes": changes}),
	}
}

const (
	bitbucketRead   = "curl --config - -sf "
	bitbucketFollow = "curl --config - -sfL "
	bitbucketRepo   = "https://api.bitbucket.org/2.0/repositories/acme/app"
	bitbucketAPI    = bitbucketRepo + "/pullrequests/7"
)

// bitbucketLastPage is a last page of one comment with the given paging.
func bitbucketLastPage(paging string) string {
	return `{"values":[{"id":109,"content":{"raw":"x"},"inline":{"path":"a.go","to":1}}],` + paging + `}`
}

func bitbucketThreadPages() []string {
	return []string{
		bitbucketFollow + bitbucketAPI + "/comments?pagelen=100",
		bitbucketFollow + bitbucketAPI + "/comments?page=2",
	}
}

// endlessBitbucket hands out a fresh next URL on every page.
func endlessBitbucket() func(string) (core.Result, bool) {
	pages := 0
	return func(line string) (core.Result, bool) {
		if !strings.HasPrefix(line, bitbucketFollow+bitbucketAPI+"/comments") {
			return core.Result{}, false
		}
		pages++
		return core.Result{Stdout: `{"values":[],"next":"` + bitbucketAPI + `/comments?page=x` + strconv.Itoa(pages) + `"}`}, true
	}
}

func bitbucketParity(t *testing.T, story *parityStory) parityRoutes {
	t.Helper()
	pages := bitbucketThreadPages()
	rows := make([]any, 0, len(story.Changed))
	for _, path := range story.Changed {
		rows = append(rows, map[string]any{"new": map[string]any{"path": path}, "status": "modified"})
	}
	pull := map[string]any{
		"state": "OPEN", "draft": false, "summary": map[string]any{"raw": parityBody},
		"source":       map[string]any{"commit": map[string]any{"hash": parityNewHead}},
		"participants": []any{},
	}
	check := map[string]any{"type": "git_mergeability_check", "status": "PASSED", "reason": "clean", "required": true, "blocking": false}
	return parityRoutes{
		pages[0]:                     {Stdout: fixture(t, "bitbucket/threads-1.json")},
		pages[1]:                     {Stdout: fixture(t, "bitbucket/threads-2.json")},
		bitbucketRead + bitbucketAPI: marshal(t, pull),
		bitbucketRead + "https://api.bitbucket.org/2.0/user":     {Stdout: `{"uuid":"{u-bot}","nickname":"verdict-bot"}`},
		bitbucketFollow + bitbucketAPI + "/mergeability/checks":  marshal(t, map[string]any{"values": []any{check}}),
		bitbucketFollow + bitbucketAPI + "/statuses?pagelen=100": {Stdout: `{"values":[]}`},
		bitbucketFollow + bitbucketRepo + "/diffstat/" + parityNewHead + ".." + parityHead + "?topic=false&pagelen=100": marshal(t,
			map[string]any{"values": rows}),
	}
}

const (
	forgejoRead = "curl --config - -sf "
	forgejoRepo = "https://forgejo.invalid/api/v1/repos/acme/app"
	forgejoPull = forgejoRepo + "/pulls/7"
)

// forgejoReviewsPage is one page of the review list, which `-i` reads for the
// total in its header.
func forgejoReviewsPage(page int) string {
	return forgejoRead + "-i " + forgejoPull + "/reviews?limit=50&page=" + strconv.Itoa(page)
}

func forgejoThreadPages() []string {
	return []string{forgejoRead + forgejoPull + "/reviews/301/comments", forgejoRead + forgejoPull + "/reviews/302/comments"}
}

// forgejoSignalPage is the review list's last page, the one that says whether
// the walk is over.
func forgejoSignalPage() string { return forgejoReviewsPage(2) }

func forgejoParity(t *testing.T, story *parityStory) parityRoutes {
	t.Helper()
	pages := forgejoThreadPages()
	files := make([]any, 0, len(story.Changed))
	for _, path := range story.Changed {
		files = append(files, map[string]any{"filename": path})
	}
	pull := map[string]any{
		"state": "open", "merged": false, "draft": false, "mergeable": true, "body": parityBody,
		"head": map[string]any{"sha": parityNewHead}, "user": map[string]any{"login": "mate"},
	}
	return parityRoutes{
		forgejoReviewsPage(1):     {Stdout: "HTTP/2 200 \r\nX-Total-Count: 2\r\n\r\n" + fixture(t, "forgejo/reviews-1.json")},
		forgejoReviewsPage(2):     {Stdout: "HTTP/2 200 \r\nX-Total-Count: 2\r\n\r\n" + fixture(t, "forgejo/reviews-2.json")},
		pages[0]:                  {Stdout: fixture(t, "forgejo/comments-301.json")},
		pages[1]:                  {Stdout: fixture(t, "forgejo/comments-302.json")},
		forgejoRead + forgejoPull: marshal(t, pull),
		forgejoRead + "https://forgejo.invalid/api/v1/user":                                         {Stdout: `{"login":"verdict-bot"}`},
		forgejoRead + "-i " + forgejoRepo + "/commits/" + parityNewHead + "/status?limit=50&page=1": {Stdout: "HTTP/2 200 \r\n\r\n{}"},
		forgejoRead + forgejoRepo + "/compare/" + parityHead + "..." + parityNewHead:                marshal(t, map[string]any{"files": files}),
	}
}

// githubLastPage is one page holding one thread, with the given paging signal.
func githubLastPage(pageInfo string) string {
	return `{"data":{"repository":{"pullRequest":{"reviewThreads":{` + pageInfo +
		`"nodes":[{"id":"t9","isResolved":true}]}}}}}`
}

// endlessGitHub hands out a fresh cursor on every page.
func endlessGitHub() func(string) (core.Result, bool) {
	pages := 0
	return func(line string) (core.Result, bool) {
		if !strings.HasPrefix(line, "gh api graphql ") {
			return core.Result{}, false
		}
		pages++
		return core.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":` +
			`{"hasNextPage":true,"endCursor":"c` + strconv.Itoa(pages) + `"},"nodes":[]}}}}}`}, true
	}
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(parityDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// parityDir is absolute because every case runs from its own bundle directory.
var parityDir = func() string {
	dir, err := filepath.Abs(filepath.Join("testdata", "hostparity"))
	if err != nil {
		panic(err)
	}
	return dir
}()

func marshal(t *testing.T, doc any) core.Result {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return core.Result{Stdout: string(raw)}
}

func ghLine(args ...string) string { return "gh " + strings.Join(args, " ") }

func githubThreadPages() []string {
	return []string{
		ghLine(readcommon.ReviewThreadsArgv("acme", "app", parityPR, "")...),
		ghLine(readcommon.ReviewThreadsArgv("acme", "app", parityPR, "p2")...),
	}
}

func githubParity(t *testing.T, story *parityStory) parityRoutes {
	t.Helper()
	pages := githubThreadPages()
	view := "gh pr view 7 --repo acme/app --json "
	return parityRoutes{
		pages[0]: {Stdout: fixture(t, "github/threads-1.json")},
		pages[1]: {Stdout: fixture(t, "github/threads-2.json")},
		view + "isDraft,mergeable,mergeStateStatus,body,state,headRefOid": marshal(t, map[string]any{
			"isDraft": false, "mergeable": "MERGEABLE", "mergeStateStatus": "CLEAN",
			"body": parityBody, "state": "OPEN", "headRefOid": parityHead,
		}),
		"gh pr checks 7 --repo acme/app --json bucket,name,state": {Stdout: "[]"},
		"gh api repos/acme/app/pulls/7 --include": {
			Stdout: "HTTP/2.0 200 OK\r\n\r\n" + `{"state":"open","head":{"sha":"` + parityHead + `"}}`,
		},
		view + "headRefOid,statusCheckRollup,reviews": {
			Stdout: `{"headRefOid":"` + parityHead + `","statusCheckRollup":[],"reviews":[]}`,
		},
		view + "headRefOid,state,mergedAt": {Stdout: `{"headRefOid":"` + parityNewHead + `","state":"OPEN"}`},
		"gh api repos/acme/app/compare/" + parityHead + "..." + parityNewHead + " --jq [.files[].filename]": marshal(t, story.Changed),
	}
}

const (
	gitlabMR      = "glab api projects/acme%2Fapp/merge_requests/7"
	gitlabThreads = gitlabMR + "/discussions?per_page=100 --paginate"
)

func gitlabThreadPages() []string { return []string{gitlabThreads} }

func gitlabParity(t *testing.T, story *parityStory) parityRoutes {
	t.Helper()
	diffs := make([]any, 0, len(story.Changed))
	for _, path := range story.Changed {
		diffs = append(diffs, map[string]any{"new_path": path})
	}
	mr := map[string]any{
		"state": "opened", "draft": false, "has_conflicts": false, "detailed_merge_status": "mergeable",
		"description": parityBody, "sha": parityNewHead, "head_pipeline": nil,
	}
	return parityRoutes{
		// glab --paginate writes one array after another.
		gitlabThreads:   {Stdout: fixture(t, "gitlab/threads-1.json") + fixture(t, "gitlab/threads-2.json")},
		gitlabMR:        marshal(t, mr),
		"glab api user": {Stdout: `{"username":"verdict-bot","name":"Verdict"}`},
		gitlabMR + "/pipelines?per_page=100 --paginate": {Stdout: "[]"},
		gitlabMR + "/approvals":                         {Stdout: `{"approved_by":[]}`},
		"glab api projects/acme%2Fapp/repository/compare?from=" + parityHead + "&to=" + parityNewHead: marshal(t,
			map[string]any{"diffs": diffs}),
	}
}

// writeParityBundle writes one posted review carrying the story's findings.
func writeParityBundle(t *testing.T, provider string, story *parityStory) {
	t.Helper()
	t.Chdir(t.TempDir())
	entries := make([]any, 0, len(story.Findings))
	for _, f := range story.Findings {
		entries = append(entries, map[string]any{
			"kind": "inline", "path": strings.ToLower(f.ID) + ".go", "side": "RIGHT", "line": 1,
			"anchored": true, "body": "Finding " + f.ID + " with enough substance to be posted.",
			"suggestion": nil, "inBounds": true, "rigor": "walked", "severity": "important",
			"sig": f.Sig, "sig_version": "1", "firstSeen": "aaaaaaa", "lastSeen": "aaaaaaa",
			"status": "open", "rationale": "", "history": []any{},
		})
	}
	dir := filepath.Join(".verdict", "state", parityPR)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]any{
		"PR.json": map[string]any{
			"provider": provider, "state": "OPEN", "headRefOid": parityHead, "head_sha": parityHead,
			"baseRefOid": strings.Repeat("b", 40), "base_sha": strings.Repeat("b", 40),
		},
		"findings.json": entries,
		"post.json": map[string]any{
			"schema_version": "1", "review": map[string]any{"id": 424242}, "head": parityHead,
			"posted_at": "2026-01-01T00:00:00Z", "confidence": nil, "security_summary": nil,
			"tool_version": "t", "prompts_hash": "h", "model": "m",
		},
	}
	for name, doc := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(marshal(t, doc).Stdout), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func parityEnv() map[string]string {
	return map[string]string{
		"AZURE_DEVOPS_ORG": azureOrg, "BITBUCKET_TOKEN": "parity-token", "FORGEJO_HOST": "https://forgejo.invalid", "FORGEJO_TOKEN": "parity-token",
	}
}

func parityRequest(host *parityHost) core.ReadRequest {
	return core.ReadRequest{
		Runtime: &core.Runtime{
			Env:       parityEnv(),
			Now:       func() time.Time { return time.Time{} },
			Commander: host,
		},
		Repo: parityRepo,
		Pr:   parityPR,
	}
}

func loadStory(t *testing.T) *parityStory {
	t.Helper()
	story := &parityStory{}
	if err := json.Unmarshal([]byte(fixture(t, "expect.json")), story); err != nil {
		t.Fatal(err)
	}
	return story
}

// gated lists the hosts with a gate verb. Turning one on without fixtures
// fails the harness.
func gated() []string {
	hosts := slices.Concat(core.ReadyProviders(), core.PRWaitProviders(), core.CalibrateProviders())
	slices.Sort(hosts)
	return slices.Compact(hosts)
}

func TestHostParity(t *testing.T) {
	story := loadStory(t)
	for _, provider := range gated() {
		wire, ok := parityWires[provider]
		if !ok {
			t.Fatalf("%s has a gate verb but no parity fixtures", provider)
		}
		t.Run(provider, func(t *testing.T) {
			writeParityBundle(t, provider, story)
			host := &parityHost{t: t, routes: wire.routes(t, story)}
			assertCounts(t, provider, host, story)
			assertWaitRows(t, provider, host, story, &wire)
			assertCalibrate(t, host, story)
		})
	}
}

// assertCounts drives the three counting gates over one story.
func assertCounts(t *testing.T, provider string, host *parityHost, story *parityStory) {
	t.Helper()
	assertReady(t, host, story)
	recheck, reason, err := postcore.RecheckThreads(t.Context(), host, parityEnv(), provider, parityRepo, parityPR, t.TempDir())
	if err != nil || recheck != story.Open {
		t.Errorf("approval recheck = %d, %q, %v; want %d open", recheck, reason, err, story.Open)
	}
	if got := reportCount(t, host); got != story.Open {
		t.Errorf("report --live counts %d open threads; want %d", got, story.Open)
	}
}

func assertReady(t *testing.T, host *parityHost, story *parityStory) {
	t.Helper()
	ready, ref := readycore.Run(t.Context(), &readycore.Request{ReadRequest: parityRequest(host)})
	if ref != nil {
		t.Fatalf("ready: %v", ref)
	}
	if ready.Data.ThreadsOpen != story.Open {
		t.Errorf("ready counts %d open threads; want %d", ready.Data.ThreadsOpen, story.Open)
	}
	unreadable := strconv.Itoa(story.Unreadable) + " live thread node(s) carry no readable resolution state"
	if !slices.ContainsFunc(ready.Warnings, func(w string) bool { return strings.HasPrefix(w, unreadable) }) {
		t.Errorf("ready warnings = %q; want %q", ready.Warnings, unreadable)
	}
	if slices.ContainsFunc(ready.Data.Blockers, unreadSignal) {
		t.Errorf("ready blockers = %+v; every read of a healthy story must be routed", ready.Data.Blockers)
	}
}

func unreadSignal(b readycore.Blocker) bool { return b.Kind == "signal-unknown" }

func reportCount(t *testing.T, host *parityHost) int {
	t.Helper()
	resp, ref := reportcore.Run(t.Context(), &reportcore.Request{
		ReadRequest: parityRequest(host),
		Flags:       reportcore.Flags{Check: "informational", Live: "auto"},
	})
	if ref != nil {
		t.Fatalf("report: %v", ref)
	}
	for _, dim := range resp.Gate.Dimensions {
		if dim.ID == "live_threads" && dim.Count != nil {
			return *dim.Count
		}
	}
	return -1
}

// assertWaitRows reads the pr-wait observation and checks it carries the same
// resolution for every inline thread.
func assertWaitRows(t *testing.T, provider string, host *parityHost, story *parityStory, wire *parityWire) {
	t.Helper()
	req := parityRequest(host)
	snapshot, err := (&readycore.WaitProbe{}).Read(t.Context(), &req, provider, "review-changed")
	if wire.readable != nil {
		if err == nil {
			t.Fatalf("pr-wait read a story with an unreadable thread resolution: %+v", snapshot)
		}
		rewriteThreadPages(t, host, wire)
		snapshot, err = (&readycore.WaitProbe{}).Read(t.Context(), &req, provider, "review-changed")
	}
	if err != nil {
		t.Fatalf("pr-wait: %v", err)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(snapshot.Threads), &rows); err != nil {
		t.Fatalf("pr-wait threads: %v", err)
	}
	resolved := map[string]bool{}
	for _, row := range rows {
		resolved[jq.StrOf(row["id"])] = row[wire.resolvedKey] == true
	}
	assertRows(t, resolved, wire.hostIDs(story.OpenIDs), false)
	assertRows(t, resolved, wire.hostIDs(story.ResolvedIDs), true)
}

// hostIDs renders story ids as the host spells them.
func (w *parityWire) hostIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if own, ok := w.ids[id]; ok {
			id = own
		}
		out = append(out, id)
	}
	return out
}

func assertRows(t *testing.T, resolved map[string]bool, ids []string, want bool) {
	t.Helper()
	for _, id := range ids {
		if got, seen := resolved[id]; !seen || got != want {
			t.Errorf("pr-wait row %s: seen %v resolved %v; want resolved %v", id, seen, got, want)
		}
	}
}

// calibrateOutcomes maps each finding's sig to its live outcome.
func calibrateOutcomes(t *testing.T, host *parityHost) (map[string]string, *core.RefusalError) {
	t.Helper()
	resp, ref := calibratecore.Run(t.Context(), &calibratecore.Request{ReadRequest: parityRequest(host)})
	if ref != nil {
		return nil, ref
	}
	rows, _ := resp.Data.Wire().Get("outcomes")
	list, ok := rows.([]any)
	if !ok {
		t.Fatalf("outcomes = %#v", rows)
	}
	out := map[string]string{}
	for _, row := range list {
		obj, ok := row.(*jq.Obj)
		if !ok {
			t.Fatalf("outcome row = %#v", row)
		}
		sig, _ := obj.Get("sig")
		result, _ := obj.Get("outcome")
		out[jq.StrOf(sig)] = jq.StrOf(result)
	}
	return out, nil
}

func assertCalibrate(t *testing.T, host *parityHost, story *parityStory) {
	t.Helper()
	got, ref := calibrateOutcomes(t, host)
	if ref != nil {
		t.Fatalf("calibrate: %v", ref)
	}
	for _, f := range story.Findings {
		if got[f.Sig] != f.Outcome {
			t.Errorf("calibrate %s = %q; want %q", f.ID, got[f.Sig], f.Outcome)
		}
	}
}

// signalLine is the route whose answer carries the paging signal: the host's
// own page when it names one, else the last thread page.
func (w *parityWire) signalLine(last string) string {
	if w.signalPage != nil {
		return w.signalPage()
	}
	return last
}

// shortReads are the ways a thread read can come back short.
func shortReads(wire *parityWire) map[string]func(*parityHost) {
	last := func(h *parityHost) (string, core.Result) {
		pages := wire.threadPages()
		line := pages[len(pages)-1]
		return line, h.routes[line]
	}
	signal := func(stdout string) func(*parityHost) {
		return func(h *parityHost) {
			line, _ := last(h)
			h.routes[wire.signalLine(line)] = core.Result{Stdout: stdout}
		}
	}
	answers := func(stdout string) func(*parityHost) {
		return func(h *parityHost) {
			line, _ := last(h)
			h.routes[line] = core.Result{Stdout: stdout}
		}
	}
	cases := map[string]func(*parityHost){
		"empty answer": answers(""),
		"blank answer": answers(" \n"),
		"failed page": func(h *parityHost) {
			line, _ := last(h)
			h.routes[line] = core.Result{Stderr: "HTTP 502: Bad Gateway", ExitCode: 1}
		},
		"truncated capture": func(h *parityHost) {
			line, res := last(h)
			res.StdoutTruncated = true
			h.routes[line] = res
		},
		"not a thread list": answers(`{"message":"nope"}`),
	}
	for name, stdout := range wire.unsignalled {
		cases[name] = signal(stdout)
	}
	if wire.endless != nil {
		cases["pages past the limit"] = func(h *parityHost) { h.endless = wire.endless }
	}
	return cases
}

// TestHostParityShortReadFailsEveryGate: a short list is never counted.
func TestHostParityShortReadFailsEveryGate(t *testing.T) {
	story := loadStory(t)
	for _, provider := range gated() {
		wire := parityWires[provider]
		for name, breakRead := range shortReads(&wire) {
			t.Run(provider+"/"+name, func(t *testing.T) {
				writeParityBundle(t, provider, story)
				host := &parityHost{t: t, routes: wire.routes(t, story)}
				breakRead(host)
				assertEveryGateRefuses(t, provider, host)
			})
		}
	}
}

func assertEveryGateRefuses(t *testing.T, provider string, host *parityHost) {
	t.Helper()
	if _, ref := readycore.Run(t.Context(), &readycore.Request{ReadRequest: parityRequest(host)}); ref == nil {
		t.Error("ready advised over a short thread read")
	}
	if open, _, err := postcore.RecheckThreads(t.Context(), host, parityEnv(), provider, parityRepo, parityPR, t.TempDir()); err == nil {
		t.Errorf("approval recheck counted %d over a short thread read", open)
	}
	if got := reportCount(t, host); got != -1 {
		t.Errorf("report --live counted %d over a short thread read", got)
	}
	req := parityRequest(host)
	if _, err := (&readycore.WaitProbe{}).Read(t.Context(), &req, provider, "review-changed"); err == nil {
		t.Error("pr-wait observed a short thread read")
	}
	if got, ref := calibrateOutcomes(t, host); ref == nil {
		t.Errorf("calibrate settled %v over a short thread read", got)
	}
}

func TestHostParityFailedCIReadBlocks(t *testing.T) {
	story := loadStory(t)
	for _, provider := range core.ReadyProviders() {
		t.Run(provider, func(t *testing.T) { assertFailedCIBlocks(t, provider, story) })
	}
}

func assertFailedCIBlocks(t *testing.T, provider string, story *parityStory) {
	t.Helper()
	wire := parityWires[provider]
	writeParityBundle(t, provider, story)
	host := &parityHost{t: t, routes: wire.routes(t, story)}
	host.routes[wire.ci] = core.Result{Stderr: "HTTP 502: Bad Gateway", ExitCode: 1}
	resp, ref := readycore.Run(t.Context(), &readycore.Request{ReadRequest: parityRequest(host)})
	if ref != nil {
		t.Fatalf("ready: %v", ref)
	}
	if resp.Ready || !slices.ContainsFunc(resp.Data.Blockers, unreadSignal) {
		t.Errorf("ready = %v, blockers %+v; want a signal-unknown blocker", resp.Ready, resp.Data.Blockers)
	}
}

// TestHostParityForeignMarkerSettlesNothing: anyone can copy a marker and a
// display name.
func TestHostParityForeignMarkerSettlesNothing(t *testing.T) {
	story := loadStory(t)
	for _, provider := range core.CalibrateProviders() {
		t.Run(provider, func(t *testing.T) { assertForeignMarker(t, provider, story) })
	}
}

func assertForeignMarker(t *testing.T, provider string, story *parityStory) {
	t.Helper()
	wire := parityWires[provider]
	writeParityBundle(t, provider, story)
	host := &parityHost{t: t, routes: wire.routes(t, story)}
	forgeRoutes(t, host, &wire)
	got, ref := calibrateOutcomes(t, host)
	if ref != nil {
		t.Fatalf("calibrate: %v", ref)
	}
	for _, f := range story.Findings {
		if got[f.Sig] != "unknown" {
			t.Errorf("calibrate %s = %q from another account's comment; want unknown", f.ID, got[f.Sig])
		}
	}
}

// rewriteThreadPages makes every thread page readable.
func rewriteThreadPages(t *testing.T, host *parityHost, wire *parityWire) {
	t.Helper()
	changed := false
	for _, line := range wire.threadPages() {
		res := host.routes[line]
		readable := wire.readable(res.Stdout)
		changed = changed || readable != res.Stdout
		res.Stdout = readable
		host.routes[line] = res
	}
	if !changed {
		t.Fatal("the rewrite made nothing readable")
	}
}

func forgeRoutes(t *testing.T, host *parityHost, wire *parityWire) {
	t.Helper()
	for _, line := range wire.threadPages() {
		res := host.routes[line]
		forged := wire.forge(res.Stdout)
		if forged == res.Stdout {
			t.Fatal("the forgery changed nothing")
		}
		res.Stdout = forged
		host.routes[line] = res
	}
}
