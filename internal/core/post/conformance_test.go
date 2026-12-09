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

// Provider conformance (STA-297): one table of hosts, and for every host three
// sources that must agree — the capability table in internal/core/hostcaps.go
// (what `fetch` advertises), the submit path driven by a fake Commander (what
// `post` actually does), and docs/manual.md (what the operator is promised). A
// host that advertises false while doing the thing, or true while doing
// nothing, fails here with the host and the disagreement named.
//
// The rows below declare only the wire contract (the exact argv each write
// uses) and the documented degradations. The capability booleans are read from
// core.CapabilitiesFor at run time, so a row can never re-declare what the
// table says and drift from it.

// The published capability columns, spelled as data.capabilities names them.
const (
	conformancePost             = "post"
	conformanceInlineAnchors    = "inline_anchors"
	conformanceApprove          = "approve"
	conformanceRequestChanges   = "request_changes"
	conformanceThreadResolution = "thread_resolution"
)

// conformanceColumns is the matrix's column order: the submit capabilities the
// manual documents per host. thread_resolution is not a submit write — it is
// the separate resolver seam, checked by TestThreadResolutionConformance — and
// the manual explains it once, in the section prose, so it has no per-host row.
var conformanceColumns = []string{
	conformancePost, conformanceInlineAnchors,
	conformanceApprove, conformanceRequestChanges,
}

// conformanceSubmitColumns are the columns docs/manual.md documents in its
// per-host submit row.
var conformanceSubmitColumns = conformanceColumns[:4]

const (
	conformanceHead      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	conformanceBase      = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	conformancePath      = "notes.txt"
	conformanceLine      = 2
	conformanceStartLine = 1
)

// conformanceGitHubReview is the exact argv GitHub's one atomic review POST
// uses. The literal is the contract: a rename in the submit path fails here
// instead of following the helper that produced it.
const conformanceGitHubReview = "gh\x00api\x00repos/acme/app/pulls/7/reviews\x00--method\x00POST\x00--input\x00-\x00--jq\x00" + postJQFilter

// conformanceGitHubLogin is the authorship read the suite scripts to a
// teammate, so a binding verdict is not downgraded for being self-authored.
const conformanceGitHubLogin = "gh\x00api\x00user\x00--jq\x00.login"

const conformanceArgvSep = "\x00"

// conformanceCommentScenario names the plain-comment scenario, the one whose
// body payload every host must carry identically.
const conformanceCommentScenario = "comment"

// conformanceReview is the review every row posts: one inline finding with a
// multi-line anchor, so a host that flattens anchors has one to flatten and a
// host that carries them has one to keep. The finding quotes the diff and the
// review receipts the bundle's one changed hunk, because the approve scenario
// binds an approval and an approval needs verified evidence.
const conformanceReview = `{"schema_version":"1","body":"> ✅ Looks good — minor note below.","approved":false,` +
	`"comments":[{"path":"` + conformancePath + `","line":2,"start_line":1,"side":"RIGHT",` +
	`"body":"Consider clarifying this line.","quote":"new line",` +
	`"rigor":"pointed","severity":"informational"}],` +
	`"receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new line"}]}`

// hostConformance is one host's row: the exact argv each write it can fire
// uses, and the degradations docs/manual.md promises for what it cannot do.
type hostConformance struct {
	// gaps is the phrase docs/manual.md's reason-code row and the operator
	// message must share, keyed by a submit capability the host lacks.
	gaps map[string]string
	// partial is the word docs/manual.md's submit row and the runtime warning
	// must share, keyed by a capability the host carries but loses part of.
	partial map[string]string
	// wireEvent is the spelling this host's payload carries for a verdict
	// event, where it differs from GitHub's vocabulary.
	wireEvent map[string]string
	// env is the environment the host's local auth gate reads.
	env      map[string]string
	provider string
	// noSubmitDoc is the phrase docs/manual.md's §Providers Gaps cell promises
	// a fetch-only host's refusal stands in for.
	noSubmitDoc string
	// bodyArgv carries the summary body. Empty means the host has no submit
	// path at all, so post refuses before any call.
	bodyArgv string
	// anchorArgv carries one anchored finding. Empty means anchors ride
	// bodyArgv inside its payload.
	anchorArgv string
	// approveArgv records an approval. Empty means the approval rides bodyArgv
	// as that payload's own verdict event.
	approveArgv string
	// lineField is the payload key this host's review comment anchors its line
	// in; empty means GitHub's `line`.
	lineField string
}

// conformanceRows is the matrix: the four hosts with a submit path, and one
// fetch-only host whose whole row must refuse.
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

// The exact argv a Forgejo post reads and writes with: `curl` on a reserved
// `.invalid` host, with the credential on stdin for reads and in a private file
// (the CONFIG placeholder) for the one write.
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

// conformanceForgejoEnv is the environment the Forgejo auth gate reads.
func conformanceForgejoEnv() map[string]string {
	return map[string]string{"FORGEJO_HOST": "https://forgejo.invalid", "FORGEJO_TOKEN": "conformance-token"}
}

// The exact argv a Bitbucket post reads and writes with: `curl` against
// the Cloud API, with the credential on stdin for reads and in a private
// file (the CONFIG placeholder) for the writes. One endpoint carries
// both the inline anchors and the summary, so the row classifies by
// stdin, not by argv.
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

// conformanceBitbucketEnv is the environment the Bitbucket auth gate reads.
func conformanceBitbucketEnv() map[string]string {
	return map[string]string{"BITBUCKET_TOKEN": "conformance-token"}
}

// The exact argv an Azure DevOps post reads and writes with: `az rest`
// against the organization URL, with the token bought for the Azure DevOps
// resource (`--resource`) and the request body staged in a private file (the
// BODY placeholder) that `az` reads through its `@file` convention. One
// endpoint — the pull request's threads — carries both the anchored threads and
// the summary thread, so the row classifies a write by its body, not its argv.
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

// conformanceAzureEnv is the environment the Azure organization gate reads.
func conformanceAzureEnv() map[string]string {
	return map[string]string{"AZURE_DEVOPS_ORG": conformanceAzureOrg}
}

// TestProviderConformance is the suite: every host answers the three
// questions, and all three answers must agree.
func TestProviderConformance(t *testing.T) {
	docs := conformanceManual(t)
	for _, row := range conformanceRows() {
		t.Run(row.provider, func(t *testing.T) {
			t.Parallel()
			conformanceCheckHost(t, docs, row)
		})
	}
}

// The exact resolve argv each host takes. The literals are the contract: a
// rename in the resolver fails here instead of following the helper that
// produced it.
const (
	conformanceGitHubResolveArgv = "gh\x00api\x00graphql\x00-f\x00query=" + queryResolveThread +
		"\x00-f\x00threadId=PRRT_kwDOacme"
	conformanceGitLabResolveArgv = "glab\x00api\x00projects/acme%2Fapp/merge_requests/7/discussions/d1?resolved=true" +
		"\x00--method\x00PUT"
)

// TestThreadResolutionConformance proves the published thread_resolution flag
// agrees with the resolver seam: a host that advertises the capability has a
// resolver, and a host without one advertises false. Flipping the flag without
// the call fails here.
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

// TestThreadResolveArgv drives each resolver and pins the one write it makes.
//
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

// TestThreadResolveHoldsTheAnswer proves a 200 that does not carry the
// resolved state is a refusal, never a receipt that claims the thread closed.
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

// TestThreadResolveRefusals proves a host without a resolver refuses typed
// before any call, and a missing commander never reaches the host.
//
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

// conformanceCheckHost runs every scenario against one host and asserts what
// the run did, what the table advertises, and what the manual promises agree.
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

// conformanceScenario is one review the suite asks a host to post: a plain
// comment, a bound request-changes, or a bound approval. A capability only
// fires under the scenario that asks for it.
type conformanceScenario struct {
	name    string
	approve string
	changes bool
	bind    bool
	force   bool
	dryRun  bool
}

// event is verdict's payload event for the scenario.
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

// conformanceScenarios are the three posts the matrix observes.
func conformanceScenarios() []conformanceScenario {
	return []conformanceScenario{
		{name: conformanceCommentScenario, approve: approveFalse},
		{name: "request-changes", approve: approveFalse, changes: true, bind: true},
		{name: "approve", approve: approveTrue, bind: true, force: true},
	}
}

// conformanceRun is everything one scripted post made observable.
type conformanceRun struct {
	response *Response
	refusal  *core.RefusalError
	root     string
	calls    [][]string
	stdin    []string
	bodies   []string
}

// conformanceEnvelopeWarnings returns the warnings the envelope carries, which
// is where an agent reads a degradation: the refusal's list when the run
// refused, the response's when it posted.
func conformanceEnvelopeWarnings(run *conformanceRun) []string {
	if run.refusal != nil {
		return run.refusal.Warnings
	}
	if run.response != nil {
		return run.response.Warnings
	}
	return nil
}

// runConformance posts one scenario against one host with a fake Commander and
// returns the calls, the payloads, and the envelope inputs.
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

// conformanceBundleDir is the bundle a conformance root holds.
func conformanceBundleDir(root string) string {
	return filepath.Join(root, ".verdict", "state", "7")
}

// conformanceBundle writes the reviewed bundle every row posts from and
// returns its root.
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

// conformanceCommander scripts the reads and writes one host may make. A host
// with no submit path gets an empty script, so any call it makes fails as an
// unexpected argv instead of passing silently.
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

// conformanceForgejoCommander scripts one Forgejo post. The write answers with
// the state the scenario asked for, which is what a submitted review reads back
// as: a host that created a draft would answer PENDING and the post-condition
// would refuse it.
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

// conformanceForgejoAnswer renders the `curl -i` document one created review
// answers with.
func conformanceForgejoAnswer(state string) string {
	return "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n\r\n" +
		`{"id":901,"state":"` + state + `","commit_id":"` + gitlabHead + `",` +
		`"submitted_at":"2026-11-02T12:00:00Z","html_url":"https://forgejo.invalid/acme/app/pulls/7#issuecomment-901"}` +
		"\n"
}

// conformanceBitbucketCommander scripts one Bitbucket post: the PR head, the
// token user, an empty comment list, one created-comment answer shared by the
// inline and summary writes, and a 204 approval.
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

// conformanceAzureCommander scripts one Azure post: the pull head (read by the
// drift check, the publication read, and the pre-write guard), the
// authenticated identity the authorship gate compares, an empty thread list,
// and one created-thread answer shared by the anchored and summary writes.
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

// conformanceTool is the CLI a host's submit path spawns; every other argv on
// that row is a disagreement. It reads the host seam rather than a table, so a
// host whose seam names another tool fails here.
func conformanceTool(provider string) string {
	writer, _, _ := hostFor(provider)
	return writer.tool()
}

// writeCounts is what the submit path actually did, counted per capability
// column rather than per call: one call can carry a body, an anchor, and a
// verdict at once.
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

// observe counts the writes one run fired, from the calls and their payloads —
// never from the table.
func (row *hostConformance) observe(t *testing.T, run *conformanceRun) writeCounts {
	t.Helper()
	var counts writeCounts
	for i, call := range run.calls {
		counts = counts.add(row.writeCount(t, run, i, call))
	}
	return counts
}

// writeCount counts what one call wrote for this host's shape.
func (row *hostConformance) writeCount(t *testing.T, run *conformanceRun, i int, call []string) writeCounts {
	t.Helper()
	if row.bodyArgv == "" {
		// No submit path: any call at all is the disagreement.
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

// sharedEndpointWrite counts a write on a host whose one endpoint carries both
// the anchors and the body: the payload decides which, never the table.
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

// bitbucketWrite counts one comments write: an inline anchor is the
// finding write, a general comment is the summary-body write. The row
// shares one argv for both, so the stdin decides, never the table.
func (row *hostConformance) bitbucketWrite(t *testing.T, stdin string) writeCounts {
	t.Helper()
	payload := conformancePayload(t, stdin)
	if _, inline := payload["inline"].(map[string]any); inline {
		return writeCounts{anchors: 1}
	}
	return writeCounts{post: 1}
}

// azureThreadWrite counts one threads write: a thread carrying a
// threadContext is the finding write, a general thread is the summary-body
// write. Azure shares one endpoint and one argv for both, so the body decides,
// never the table.
func (row *hostConformance) azureThreadWrite(t *testing.T, body string) writeCounts {
	t.Helper()
	payload := conformancePayload(t, body)
	if _, inline := payload["threadContext"].(map[string]any); inline {
		return writeCounts{anchors: 1}
	}
	return writeCounts{post: 1}
}

// bodyWrite counts what the summary-body payload carried. A verdict counts as
// a host write only where the host takes it that way: on an atomic host the
// review payload's event is the write, while a replay host's payload event is
// verdict's own record of what it asked for.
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

// hostEvent is the spelling this host's payload carries for one verdict event:
// GitHub's vocabulary unless the row declares another.
func (row *hostConformance) hostEvent(event string) string {
	if mapped, ok := row.wireEvent[event]; ok {
		return mapped
	}
	return event
}

// conformancePayload decodes one posted stdin body.
func conformancePayload(t *testing.T, raw string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("posted body is not one JSON object: %v\n%s", err, raw)
	}
	return doc
}

// conformanceMap reads one decoded JSON object, reporting nil for anything
// else.
func conformanceMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

// conformanceCheckScenario checks one run against the post capability: a host
// with no submit path refuses before any call, and a host that posts only ever
// spawns its own CLI.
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

// conformanceCheckRefusal proves a fetch-only host refuses the post before any
// call, and that the refusal names the host and the gap instead of an empty
// impossibility.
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

// conformanceCheckMatrix asserts the three sources agree, column by column.
func conformanceCheckMatrix(t *testing.T, row *hostConformance, caps core.HostCapabilities, counts writeCounts, sent string, docs conformanceDocs) {
	t.Helper()
	for _, column := range conformanceColumns {
		conformanceCheckColumn(t, row, caps, counts, column, sent, docs)
	}
}

// conformanceCheckColumn checks one capability column: the table's boolean
// against the writes the submit path fired, then the documented gap.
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

// conformanceCheckGap checks one submit column's documentation.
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

// conformanceCheckMissing checks one absent submit capability: the manual's
// reason-code row and the operator message must share one phrase. A fetch-only
// host has one documented refusal for its whole row, so its columns only have
// to share one cause; conformanceCheckNoSubmitDoc checks that promise.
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

// conformanceCheckPhrase checks the documented phrase, both ends of it: the
// manual's reason-code meaning and the message the operator reads.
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

// conformanceCheckSubmitRow checks the manual's per-host submit row against the
// table.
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

// conformanceCheckSubmitCell checks one host's Gaps cell: every submit
// capability the host lacks is named, and a host that carries all four keeps
// the cell empty.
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

// conformanceCheckNoSubmitDoc checks a fetch-only host's documented refusal:
// the manual's §Providers row names the gap the refusal stands in for.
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

// conformanceCheckPartial checks a documented partial loss: a capability the
// host carries, but not whole.
func conformanceCheckPartial(t *testing.T, row *hostConformance, caps core.HostCapabilities, sent string, docs conformanceDocs) {
	t.Helper()
	for _, column := range conformanceSubmitColumns {
		if concept, documented := row.partial[column]; documented {
			conformanceCheckPartialColumn(t, row, caps, column, concept, sent, docs.partialSurface(row))
		}
	}
}

// partialSurface is where the manual documents a host's partial losses: its
// submit row when that row lists gaps, the section prose when the row is "—"
// because the host carries every capability the table publishes.
func (d conformanceDocs) partialSurface(row *hostConformance) string {
	cell := d.submit[row.provider]
	if strings.TrimSpace(cell) == "—" {
		return d.prose
	}
	return cell
}

// conformanceCheckPartialColumn checks one documented partial loss: the
// manual's submit row and the runtime message must name the same limitation,
// and the table must still say the host carries the capability.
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

// conformanceCheckVerdictSum proves review_verdicts is the derived sum of the
// two split flags in both directions: what the table derives, and what the
// submit path can actually write.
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

// conformanceCheckBody proves the body write carried the review: the review
// prose with its hidden repeat marker, the reviewed commit where the host takes
// one in the payload, and no anchor on a host that cannot carry one.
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

// bodyPayloads decodes the summary-body writes one run sent.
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

// bitbucketBodyPayloads decodes the summary writes: one endpoint carries
// both the inline anchors and the body, so only the general comments count.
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

// conformanceBitbucketBody reads the summary comment's raw body into the
// payload shape the body check reads, reporting whether the write was
// the summary rather than an inline anchor.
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

// azureBodyPayloads decodes the summary writes: one endpoint carries both
// the anchored threads and the body, so only the general threads count.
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

// conformanceAzureThreadContent reads the opening comment's content, which is
// where an Azure thread carries its body.
func conformanceAzureThreadContent(payload map[string]any) string {
	comments := jq.Elements(payload[fieldComments])
	if len(comments) == 0 {
		return ""
	}
	return jq.StrOf(conformanceMap(comments[0])["content"])
}

// verbInPayload reports whether the host takes its verdicts in the body
// payload's own event field, which is what an atomic review does. Azure takes
// no verdict at all, and a thread carries no commit pin, so neither the event
// nor the reviewed commit rides its payload.
func (row *hostConformance) verbInPayload() bool {
	return row.approveArgv == "" && row.provider != providerAzure
}

// head is the commit the row reviews.
func (row *hostConformance) head() string {
	if row.provider == providerGitHub {
		return conformanceHead
	}
	return gitlabHead
}

// anchoredFinding is one finding a run sent as an anchored comment, in the
// shape the host's own API names it.
type anchoredFinding struct {
	path  string
	head  string
	line  int
	start int
}

// conformanceCheckAnchors proves the anchor write carries the reviewed finding,
// and that a host whose row documents flattening shows the loss in the position
// it writes instead of silently sending it anyway.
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

// conformanceCheckAnchor checks one anchored finding against the review.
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

// anchoredFindings decodes the anchored findings one run sent: review comments
// on an atomic host, discussion positions on a replay host.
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

// conformanceBitbucketAnchor reads the one anchor an inline comment
// carries, reporting nothing for a summary write.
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

// conformanceAzureAnchor reads the one anchor a thread's threadContext
// carries, reporting nothing for the general summary thread. Azure's path
// carries the leading slash the API requires, so the check reads the tree
// path back out of it.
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

// conformanceReviewComments reads the comments one atomic review carried. A
// host whose comment shape names the line differently passes its own key.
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

// conformanceDiscussionAnchor reads the one anchor a discussion position
// carries.
func conformanceDiscussionAnchor(t *testing.T, stdin string) anchoredFinding {
	t.Helper()
	pos := conformanceMap(conformancePayload(t, stdin)["position"])
	return anchoredFinding{
		path: jq.StrOf(pos["new_path"]), head: jq.StrOf(pos["head_sha"]),
		line: conformanceInt(pos["new_line"]), start: conformanceInt(pos["start_line"]),
	}
}

// conformanceInt reads one integer field, reporting 0 when it is missing.
func conformanceInt(v any) int {
	if n, ok := jq.IntOf(v); ok {
		return n
	}
	return 0
}

// advertisedCapability reads one column of the capability table. The switch is
// the published column list: a column added to data.capabilities without a case
// here fails the suite instead of passing silently.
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

// capabilityWrites reads one column of the observed counts.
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

// missingSubmitColumns lists the submit capabilities the table says this host
// cannot carry.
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

// reasonFor returns the published reason the table carries for one absent
// capability.
func reasonFor(caps core.HostCapabilities, column string) string {
	for _, gap := range caps.Unsupported() {
		if gap.Capability == column {
			return gap.Reason
		}
	}
	return ""
}

// conformanceHints is the per-column seam hint a mismatch reports.
type conformanceHints struct {
	post    string
	anchors string
	approve string
	changes string
}

// carriedBy names the call a capability would ride on this host, so a failure
// points at the seam instead of only the flag.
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

// hints builds the per-column failure hints once.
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

// conformanceEither picks one of two strings.
func conformanceEither(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}

// conformanceArgvText renders one argv for a failure message.
func conformanceArgvText(argv string) string {
	return strings.ReplaceAll(argv, conformanceArgvSep, " ")
}

// TestConformanceReasonCodes proves the table's reasons are the published set:
// every absent capability carries one, every code the table emits is
// documented, and every documented code is emitted by a host or named as
// reserved with the host that would emit it.
func TestConformanceReasonCodes(t *testing.T) {
	t.Parallel()
	docs := conformanceManual(t)
	emitted := conformanceEmittedReasons(t, docs)
	for _, code := range slices.Sorted(maps.Keys(docs.codes)) {
		conformanceCheckCode(t, code, emitted[code])
	}
	conformanceCheckThreadProse(t, docs)
}

// conformanceCheckCode checks one published code: a host emits it, or it is
// reserved and proven reachable.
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

// reservedCode is a published code no shipped host emits, with the synthetic
// host that proves the code stays reachable.
type reservedCode struct {
	capability string
	caps       core.HostCapabilities
}

// reservedReasons names the codes no shipped host emits: every posting host
// carries inline anchors today, and every posting host but Azure carries an
// approval write. A code here is reserved, not dead — the first body-only host
// emits `no-inline-anchors` through submitReason.
var reservedReasons = map[string]reservedCode{
	"no-inline-anchors": {
		caps:       core.HostCapabilities{Provider: "anchors-only", Fetch: true, Post: true, Approve: true, RequestChanges: true},
		capability: conformanceInlineAnchors,
	},
}

// conformanceCheckReserved proves a reserved code is reachable: the synthetic
// host reports it for the capability the code explains.
func conformanceCheckReserved(t *testing.T, code string, reserved reservedCode) {
	t.Helper()
	for _, gap := range reserved.caps.Unsupported() {
		if gap.Reason == code && gap.Capability == reserved.capability {
			return
		}
	}
	t.Errorf("reserved code %q is not reachable: %s reports %v", code, reserved.caps.Provider, reserved.caps.Unsupported())
}

// conformanceEmittedReasons collects every reason the table reports for the
// suite's hosts and for an unknown provider, keyed by code.
func conformanceEmittedReasons(t *testing.T, docs conformanceDocs) map[string][]string {
	t.Helper()
	emitted := map[string][]string{}
	for _, provider := range append(conformanceProviders(), "codeberg") {
		conformanceEmitHost(t, docs, provider, emitted)
	}
	return emitted
}

// conformanceEmitHost records the reasons one provider's row reports and checks
// each sits beside a false flag and a published code.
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

// conformanceEmitReactions records the cause a host gives for having no
// reactions. Reactions are not a posting capability, so it is reported beside
// the table, not inside Unsupported.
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

// conformanceCheckThreadProse checks the promise the manual makes in the
// section prose instead of per host: the hosts that carry thread_resolution
// are named with the mutation, and the host that does not says why.
func conformanceCheckThreadProse(t *testing.T, docs conformanceDocs) {
	t.Helper()
	if !strings.Contains(docs.prose, "threads resolve") {
		t.Error("docs/manual.md no longer names the threads resolve mutation in the Providers prose")
	}
	if !strings.Contains(docs.prose, "no documented resolve endpoint") {
		t.Error("docs/manual.md no longer says Forgejo has no documented resolve endpoint")
	}
}

// conformanceProviders lists the hosts the matrix covers.
func conformanceProviders() []string {
	providers := make([]string, 0, len(conformanceRows()))
	for _, row := range conformanceRows() {
		providers = append(providers, row.provider)
	}
	return providers
}

// conformanceDocs is the documentation side of the matrix: the published reason
// codes, the §Providers Gaps cell and the submit-table Gaps cell per host, and
// the section prose.
type conformanceDocs struct {
	codes     map[string]string
	providers map[string]string
	submit    map[string]string
	prose     string
}

// add files one table row under the table its column count names.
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

// conformanceManual reads docs/manual.md and slices the provider contract the
// suite checks. It reads the real file rather than a fixture: the manual is the
// operator contract, and a passing test that stopped reading it would certify
// nothing.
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

// conformanceSection returns the body under one exact heading, up to the next
// second-rank heading: the provider section owns its paragraph tables and its
// `### Submit` subsection.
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

// conformanceTableRows returns the data rows of every pipe table in s: cells
// trimmed, header and separator rows dropped by the backticked-name rule.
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

// conformanceBackticked reports whether a table's first cell is a backticked
// name, which is how the manual marks a data row (a host or a reason code).
func conformanceBackticked(cell string) bool {
	return len(cell) > 2 && strings.HasPrefix(cell, "`") && strings.HasSuffix(cell, "`")
}

// conformanceModuleRoot walks up from the test's working directory to the
// checkout root, so the suite reads the real manual wherever `go test` runs.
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

// TestConformanceDryRunBytes proves a degradation reaches the bytes a
// `post --dry-run --json` prints: the requested event and the documented gap
// ride the envelope the CLI renders, and no write fires. A host that carries
// the verdict must not print another host's degradation sentence.
func TestConformanceDryRunBytes(t *testing.T) {
	for _, row := range conformanceRows() {
		t.Run(row.provider, func(t *testing.T) {
			t.Parallel()
			conformanceCheckDryRun(t, row)
		})
	}
}

// conformanceCheckDryRun posts the request-changes scenario as a dry run and
// reads the bytes it would print.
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

// conformanceCheckDryRunBytes asserts the degradation rides the printed bytes.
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

// conformanceCheckContains fails when got misses want.
func conformanceCheckContains(t *testing.T, provider, surface, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("%s: %s miss %s:\n%s", provider, surface, want, got)
	}
}

// TestConformanceReceiptRecord proves a degraded post is visible in the record
// it leaves: post.json carries the state the host accepted, while the envelope
// carries the event verdict asked for, so the pair shows the loss — and the
// receipt's withheld entry names the capability and the published reason code,
// so the loss does not depend on an envelope a later reader no longer has.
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

// TestConformanceReceiptWithheld separates the two receipts a GitLab post can
// leave. A bound request-changes the host cannot carry records the withheld
// capability, its published reason code, and the event the run asked for beside
// review.state=commented — where a plain comment leaves review.state=commented
// with no withheld key at all. Without the field the two receipts differ
// nowhere a later reader looks; an undegraded post carries no noise.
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

// conformanceCheckWithheld asserts one withheld entry: the capability row the
// table publishes, its reason code, and the binding event the run asked for.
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

// conformanceReceipt reads a posted bundle's receipt, raw and decoded.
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

// conformanceRow returns one row by provider.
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

// conformanceGapPhrases lists every degradation phrase a row documents, in a
// deterministic order.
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

// conformanceEnvelopeBytes renders the envelope exactly as the CLI prints it
// for `post --json`: the frozen key order over the ordered data object.
func conformanceEnvelopeBytes(t *testing.T, resp *Response) string {
	t.Helper()
	return jq.PrettyOrdered(RenderPostEnvelope(resp))
}
