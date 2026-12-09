package readycore_test

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	readycore "github.com/stainless-code/verdict/internal/core/ready"
)

const (
	bbHead  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	bbShort = "aaaaaaaaaaaa"
	bbAPI   = "https://api.bitbucket.org/2.0/repositories/acme/app"
	bbPull  = bbAPI + "/pullrequests/5201"
	bbRead  = "curl --config - -sf "
	bbList  = "curl --config - -sfL "

	bbChecksRoute   = bbList + bbPull + "/mergeability/checks"
	bbStatusesRoute = bbList + bbPull + "/statuses?pagelen=100"
	bbCommentsRoute = bbList + bbPull + "/comments?pagelen=100"
	bbPullRoute     = bbRead + bbPull
)

// bbCommander answers exact argv lines; anything else is a failed read.
type bbCommander struct {
	routes map[string]core.Result
	// once names routes that answer a single time; a repeat is a failed read.
	once  map[string]bool
	calls []string
}

func (*bbCommander) LookPath(string) error { return nil }

func (c *bbCommander) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	line := strings.Join(cmd.Argv, " ")
	if c.once[line] && c.called(line) {
		c.calls = append(c.calls, line)
		return core.Result{Stderr: "HTTP 404", ExitCode: 1}, nil
	}
	c.calls = append(c.calls, line)
	if res, ok := c.routes[line]; ok {
		return res, nil
	}
	return core.Result{Stderr: "unrouted", ExitCode: 1}, nil
}

func (c *bbCommander) called(route string) bool { return slices.Contains(c.calls, route) }

func (c *bbCommander) count(route string) int {
	return len(slices.DeleteFunc(slices.Clone(c.calls), func(call string) bool { return call != route }))
}

func bbPullJSON(state string, draft bool, head string) string {
	d := "false"
	if draft {
		d = "true"
	}
	return `{"state":"` + state + `","draft":` + d + `,"summary":{"raw":"` + gitlabLongDescription + `"},` +
		`"source":{"commit":{"hash":"` + head + `"}},"participants":[]}`
}

func bbGit(status, reason string, blocking bool) string {
	b := "false"
	if blocking {
		b = "true"
	}
	r := ""
	if reason != "" {
		r = `,"reason":"` + reason + `"`
	}
	return `{"type":"git_mergeability_check","status":"` + status + `"` + r + `,"required":true,"blocking":` + b + `}`
}

func bbValues(rows ...string) core.Result {
	return core.Result{Stdout: `{"values":[` + strings.Join(rows, ",") + `]}`}
}

func bbStatus(key, state, commit string) string {
	return `{"key":"` + key + `","state":"` + state + `","links":{"commit":{"href":"` + bbAPI + `/commit/` + commit + `"}}}`
}

// bbStatusWith is one status whose own members are given, beside its commit link.
func bbStatusWith(members, commit string) string {
	return `{"links":{"commit":{"href":"` + bbAPI + `/commit/` + commit + `"}}` + members + `}`
}

// bbHealthy is every read of a clean, open pull request.
func bbHealthy() *bbCommander {
	return &bbCommander{routes: map[string]core.Result{
		bbPullRoute:     {Stdout: bbPullJSON("OPEN", false, bbHead)},
		bbChecksRoute:   bbValues(bbGit("PASSED", "clean", false)),
		bbStatusesRoute: bbValues(bbStatus("build", "SUCCESSFUL", bbHead)),
		bbCommentsRoute: bbValues(),
	}}
}

func writeBitbucketReadyBundle(t *testing.T) {
	t.Helper()
	_, rs := complianceResolved(t)
	rs.Outcomes = []config.CheckObservation{{
		Check: "head-current", Group: rs.Resolved.Plan.Groups[0].ID, Head: bbHead, Passed: true,
	}}
	bundle := writeReadyBundle(t, rs)
	write(t, filepath.Join(bundle, "PR.json"),
		`{"provider":"bitbucket","number":5201,"head_sha":"`+bbHead+`","state":"open"}`)
	write(t, filepath.Join(bundle, "findings.json"), `[]`)
}

func runBitbucketReady(t *testing.T, cmdr core.Commander) (*readycore.Response, *core.RefusalError) {
	t.Helper()
	writeBitbucketReadyBundle(t)
	req := &readycore.Request{Check: true}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: cmdr, Env: map[string]string{"BITBUCKET_TOKEN": "tok"}},
		Repo:    "acme/app", Pr: "5201",
	}
	return readycore.Run(context.Background(), req)
}

func mustReady(t *testing.T, cmdr core.Commander) *readycore.Response {
	t.Helper()
	resp, ref := runBitbucketReady(t, cmdr)
	if ref != nil {
		t.Fatalf("ready refusal: %v", ref)
	}
	return resp
}

func TestReadyBitbucketClean(t *testing.T) {
	resp := mustReady(t, bbHealthy())
	if !resp.Ready || len(resp.Data.Blockers) != 0 || resp.Data.MergeState != "CLEAN" || resp.Data.Mergeable != "MERGEABLE" {
		t.Fatalf("ready %v, %+v, %s/%s", resp.Ready, resp.Data.Blockers, resp.Data.Mergeable, resp.Data.MergeState)
	}
	if resp.Data.CI.Total != 1 || resp.Data.CI.Failing != 0 {
		t.Errorf("ci = %+v", resp.Data.CI)
	}
}

// TestReadyBitbucketMergeChecks pins the Q3 rule: git mergeability the host
// could not establish blocks, and is never read as the absence of a conflict.
func TestReadyBitbucketMergeChecks(t *testing.T) {
	const unknown = "signal-unknown"
	for _, tc := range []bbMergeCase{
		{
			name: "conflicts", checks: bbValues(bbGit("FAILED", "conflicts", true)), kinds: "conflict",
			mergeable: "CONFLICTING", mergeState: "BLOCKED",
		},
		{
			name: "blocked by a restriction", checks: bbValues(bbGit("PASSED", "clean", false),
				`{"type":"standard_merge_check","status":"FAILED","required":true,"blocking":true}`),
			kinds: "", mergeable: "MERGEABLE", mergeState: "BLOCKED",
		},
		{
			name: "unevaluated", checks: bbValues(bbGit("UNKNOWN", "", false)), kinds: unknown,
			mergeable: "UNKNOWN", mergeState: "UNKNOWN",
		},
		{
			name: "merge impossible", checks: bbValues(bbGit("FAILED", "merge_impossible", true)), kinds: unknown,
			mergeable: "UNKNOWN", mergeState: "BLOCKED",
		},
		{
			name: "pending", checks: bbValues(bbGit("PENDING", "", false)), kinds: unknown,
			mergeable: "UNKNOWN", mergeState: "UNKNOWN",
		},
		{
			name: "no git check", checks: bbValues(`{"type":"pullrequest_state_check","status":"PASSED","required":true,"blocking":false}`),
			kinds: unknown, mergeable: "UNKNOWN", mergeState: "UNKNOWN",
		},
		{
			name: "two git checks", checks: bbValues(bbGit("PASSED", "clean", false), bbGit("PASSED", "clean", false)),
			kinds: unknown, mergeable: "UNKNOWN", mergeState: "UNKNOWN",
		},
		{name: "no checks at all", checks: bbValues(), kinds: unknown, mergeable: "UNKNOWN", mergeState: "UNKNOWN"},
		{
			name: "unreadable row", checks: bbValues(bbGit("PASSED", "clean", false), `{"type":"x"}`), kinds: unknown,
			mergeable: "UNKNOWN", mergeState: "UNKNOWN",
		},
		{
			name: "not a list", checks: core.Result{Stdout: `{"values":{}}`}, kinds: unknown,
			mergeable: "UNKNOWN", mergeState: "UNKNOWN",
		},
		{
			name: "failed read", checks: core.Result{Stderr: "HTTP 429", ExitCode: 1}, kinds: unknown,
			mergeable: "UNKNOWN", mergeState: "UNKNOWN",
		},
	} {
		checkBitbucketMerge(t, &tc)
	}
}

// bbMergeCase is one merge-checks answer and what ready makes of it.
type bbMergeCase struct {
	name, kinds, mergeable, mergeState string
	checks                             core.Result
}

// checkBitbucketMerge holds one answer to its verdict, and to never saying the
// conflict is treated as absent when mergeability is unknown.
func checkBitbucketMerge(t *testing.T, tc *bbMergeCase) {
	t.Helper()
	cmdr := bbHealthy()
	cmdr.routes[bbChecksRoute] = tc.checks
	resp := mustReady(t, cmdr)
	if resp.Ready != (tc.kinds == "") || blockerKinds(resp.Data.Blockers) != tc.kinds ||
		resp.Data.Mergeable != tc.mergeable || resp.Data.MergeState != tc.mergeState {
		t.Errorf("%s: ready %v, blockers %q, %s/%s", tc.name, resp.Ready, blockerKinds(resp.Data.Blockers),
			resp.Data.Mergeable, resp.Data.MergeState)
	}
	if slices.ContainsFunc(resp.Warnings, func(w string) bool { return strings.Contains(w, "conflict treated as absent") }) {
		t.Errorf("%s: warns that the conflict is treated as absent", tc.name)
	}
}

func TestReadyBitbucketDraftAndClosed(t *testing.T) {
	cmdr := bbHealthy()
	cmdr.routes[bbPullRoute] = core.Result{Stdout: bbPullJSON("OPEN", true, bbHead)}
	if resp := mustReady(t, cmdr); resp.Ready || blockerKinds(resp.Data.Blockers) != "draft" {
		t.Errorf("draft: ready %v, %q", resp.Ready, blockerKinds(resp.Data.Blockers))
	}
	for state, want := range map[string]string{"MERGED": "MERGED", "DECLINED": "CLOSED", "SUPERSEDED": "CLOSED"} {
		cmdr = bbHealthy()
		cmdr.routes[bbPullRoute] = core.Result{Stdout: bbPullJSON(state, false, bbHead)}
		resp := mustReady(t, cmdr)
		if resp.Ready || resp.Data.State != want || cmdr.called(bbChecksRoute) {
			t.Errorf("%s: ready %v, state %q, merge checks read %v", state, resp.Ready, resp.Data.State, cmdr.called(bbChecksRoute))
		}
	}
}

// TestReadyBitbucketRefusesAShapelessPull: a read that names no state or draft
// flag is no read, never an open pull request that is not a draft.
func TestReadyBitbucketRefusesAShapelessPull(t *testing.T) {
	for _, answer := range []string{
		``, `{}`, `[]`, `null`, `{"state":"OPEN"}`, `{"draft":false}`, `{"state":"WEIRD","draft":false}`,
		`{"state":"OPEN","draft":"false"}`, `{"state":7,"draft":false}`,
	} {
		cmdr := bbHealthy()
		cmdr.routes[bbPullRoute] = core.Result{Stdout: answer}
		if resp, ref := runBitbucketReady(t, cmdr); ref == nil || ref.Code != "pr-read-failed" {
			t.Errorf("%q: answered %v, %v", answer, resp, ref)
		}
	}
	cmdr := bbHealthy()
	cmdr.routes[bbPullRoute] = core.Result{Stderr: "HTTP 404", ExitCode: 1}
	if _, ref := runBitbucketReady(t, cmdr); ref == nil || ref.Code != "pr-read-failed" {
		t.Errorf("a failed read answered %v", ref)
	}
}

// TestReadyBitbucketCI pins the statuses rule: only the head's own count, and
// a status that cannot be tied to a commit is no status.
func TestReadyBitbucketCI(t *testing.T) {
	const other = "cccccccccccccccccccccccccccccccccccccccc"
	for _, tc := range []struct {
		name, pull, kinds string
		commit            core.Result
		statuses          core.Result
		failing, total    int
	}{
		{
			name: "failed", statuses: bbValues(bbStatus("lint", "FAILED", bbHead), bbStatus("build", "SUCCESSFUL", bbHead)),
			kinds: "ci-failing", failing: 1, total: 2,
		},
		{name: "stopped", statuses: bbValues(bbStatus("lint", "STOPPED", bbHead)), kinds: "ci-failing", failing: 1, total: 1},
		{name: "running", statuses: bbValues(bbStatus("lint", "INPROGRESS", bbHead)), total: 1},
		{
			name: "an older commit's failure", statuses: bbValues(bbStatus("lint", "FAILED", other), bbStatus("a", "SUCCESSFUL", bbHead)),
			total: 1,
		},
		{name: "none", statuses: bbValues()},
		{
			name: "abbreviated like the head", statuses: bbValues(bbStatus("lint", "FAILED", bbShort)),
			pull: bbPullJSON("OPEN", false, bbShort), commit: bbValues(), kinds: "ci-failing", failing: 1, total: 1,
		},
		{name: "no commit link", statuses: bbValues(`{"key":"lint","state":"FAILED"}`), kinds: "signal-unknown"},
		{
			name: "link to no commit", statuses: bbValues(`{"key":"lint","state":"FAILED","links":{"commit":{"href":"https://x/commit/../user"}}}`),
			kinds: "signal-unknown",
		},
		{name: "state missing", statuses: bbValues(bbStatusWith(`,"key":"lint"`, bbHead)), kinds: "signal-unknown"},
		{name: "state null", statuses: bbValues(bbStatusWith(`,"key":"lint","state":null`, bbHead)), kinds: "signal-unknown"},
		{name: "state not a string", statuses: bbValues(bbStatusWith(`,"key":"lint","state":7`, bbHead)), kinds: "signal-unknown"},
		{name: "state the host does not define", statuses: bbValues(bbStatus("lint", "PAUSED", bbHead)), kinds: "signal-unknown"},
		{
			name: "another commit's odd state", statuses: bbValues(bbStatus("lint", "PAUSED", other), bbStatus("a", "SUCCESSFUL", bbHead)),
			total: 1,
		},
		{name: "failed read", statuses: core.Result{Stderr: "HTTP 502", ExitCode: 1}, kinds: "signal-unknown"},
		{name: "second page unreadable", statuses: core.Result{
			Stdout: `{"values":[],"next":7}`,
		}, kinds: "signal-unknown"},
	} {
		cmdr := bbHealthy()
		cmdr.routes[bbStatusesRoute] = tc.statuses
		if tc.pull != "" {
			cmdr.routes[bbPullRoute] = core.Result{Stdout: tc.pull}
			cmdr.routes[bbRead+bbAPI+"/commit/"+bbShort] = core.Result{Stdout: `{"hash":"` + bbHead + `"}`}
		}
		resp := mustReady(t, cmdr)
		if blockerKinds(resp.Data.Blockers) != tc.kinds || resp.Data.CI.Failing != tc.failing || resp.Data.CI.Total != tc.total {
			t.Errorf("%s: blockers %q, ci %+v", tc.name, blockerKinds(resp.Data.Blockers), resp.Data.CI)
		}
	}
}

// TestReadyBitbucketStatusNamesTheHeadsAbbreviation: a status binds to the
// head by resolution, never by writing the same abbreviation. The head's own
// read resolved; the status's read does not, so the status is not the head's
// and the CI read is unknown, never a head that passed.
func TestReadyBitbucketStatusNamesTheHeadsAbbreviation(t *testing.T) {
	commit := bbRead + bbAPI + "/commit/" + bbShort
	cmdr := bbHealthy()
	cmdr.routes[bbPullRoute] = core.Result{Stdout: bbPullJSON("OPEN", false, bbShort)}
	cmdr.routes[bbStatusesRoute] = bbValues(bbStatus("build", "SUCCESSFUL", bbShort))
	cmdr.routes[commit] = core.Result{Stdout: `{"hash":"` + bbHead + `"}`}
	cmdr.once = map[string]bool{commit: true}
	resp := mustReady(t, cmdr)
	if resp.Ready || blockerKinds(resp.Data.Blockers) != "signal-unknown" || resp.Data.CI.Total != 0 {
		t.Fatalf("ready %v, blockers %q, ci %+v", resp.Ready, blockerKinds(resp.Data.Blockers), resp.Data.CI)
	}
}

// TestReadyBitbucketResolvesAnAbbreviationOnce: statuses that name one
// abbreviation cost one commit read, beside the one that named the head.
func TestReadyBitbucketResolvesAnAbbreviationOnce(t *testing.T) {
	commit := bbRead + bbAPI + "/commit/" + bbShort
	cmdr := bbHealthy()
	cmdr.routes[bbPullRoute] = core.Result{Stdout: bbPullJSON("OPEN", false, bbShort)}
	cmdr.routes[bbStatusesRoute] = bbValues(bbStatus("a", "SUCCESSFUL", bbShort), bbStatus("b", "SUCCESSFUL", bbShort))
	cmdr.routes[commit] = core.Result{Stdout: `{"hash":"` + bbHead + `"}`}
	resp := mustReady(t, cmdr)
	if resp.Data.CI.Total != 2 || cmdr.count(commit) != 2 {
		t.Errorf("ci %+v, commit reads %d, want 2 statuses and 2 reads", resp.Data.CI, cmdr.count(commit))
	}
}

// TestReadyBitbucketUnresolvedHead: CI cannot be tied to a head that was never
// named in full, so the advisory says so instead of reading no checks.
func TestReadyBitbucketUnresolvedHead(t *testing.T) {
	cmdr := bbHealthy()
	cmdr.routes[bbPullRoute] = core.Result{Stdout: bbPullJSON("OPEN", false, bbShort)}
	cmdr.routes[bbRead+bbAPI+"/commit/"+bbShort] = core.Result{Stderr: "HTTP 404", ExitCode: 1}
	resp := mustReady(t, cmdr)
	if resp.Ready || blockerKinds(resp.Data.Blockers) != "signal-unknown" || cmdr.called(bbStatusesRoute) {
		t.Fatalf("ready %v, %q, statuses read %v", resp.Ready, blockerKinds(resp.Data.Blockers), cmdr.called(bbStatusesRoute))
	}
	if !slices.ContainsFunc(resp.Warnings, func(w string) bool { return strings.Contains(w, "could not be resolved") }) {
		t.Errorf("warnings = %q", resp.Warnings)
	}
}

func TestReadyBitbucketRefusesABadTargetBeforeAnyRead(t *testing.T) {
	cmdr := bbHealthy()
	writeBitbucketReadyBundle(t)
	req := &readycore.Request{}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: cmdr, Env: map[string]string{}}, Repo: "acme/app", Pr: "5201",
	}
	_, ref := readycore.Run(context.Background(), req)
	if ref == nil || ref.Code != "auth-missing" || len(cmdr.calls) != 0 {
		t.Fatalf("ref %v after %d call(s)", ref, len(cmdr.calls))
	}
}
