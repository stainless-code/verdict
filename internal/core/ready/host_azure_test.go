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
	azHead    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	azOther   = "cccccccccccccccccccccccccccccccccccccccc"
	azOrg     = "https://dev.azure.com/acme"
	azBase    = azOrg + "/acme/_apis/git/repositories/app/pullRequests/5201"
	azProject = "8d5b0f1e-3a77-4c0e-9d3b-0a1b2c3d4e5f"
	azRead    = "az rest --method get --resource 499b84ac-1321-427f-aa17-267ca6975798 --url "
	azBuild   = "0609b952-1397-4640-95ec-e00a01b2c241"
	azMinRev  = "fa4e907d-c16b-4a4c-9dfa-4906e5d171dd"

	azPullRoute    = azRead + azBase + "?api-version=7.1"
	azIterRoute    = azRead + azBase + "/iterations?api-version=7.1"
	azStatusRoute  = azRead + azBase + "/statuses?api-version=7.1"
	azThreadsRoute = azRead + azBase + "/threads?api-version=7.1"
	azEvalRoute    = azRead + azOrg + "/acme/_apis/policy/evaluations?artifactId=" +
		"vstfs%3A%2F%2F%2FCodeReview%2FCodeReviewId%2F" + azProject + "%2F5201&$top=101&api-version=7.1-preview.1"
)

func azEnv() map[string]string { return map[string]string{"AZURE_DEVOPS_ORG": azOrg} }

// azPullJSON is one pull request in Azure's shape.
func azPullJSON(status, merge string, draft bool, head string) string {
	d := "false"
	if draft {
		d = "true"
	}
	return `{"status":"` + status + `","mergeStatus":"` + merge + `","isDraft":` + d + `,"description":"` +
		gitlabLongDescription + `","lastMergeSourceCommit":{"commitId":"` + head + `"},` +
		`"repository":{"project":{"id":"` + azProject + `"}},"createdBy":{"id":"author"}}`
}

func azIterations(sha string) core.Result {
	return core.Result{Stdout: `{"count":1,"value":[{"id":3,"sourceRefCommit":{"commitId":"` + sha + `"}}]}`}
}

func azEval(typeID, status string) string {
	return `{"status":"` + status + `","configuration":{"isEnabled":true,"isBlocking":true,"isDeleted":false,` +
		`"type":{"id":"` + typeID + `"},"settings":{"displayName":"gate-` + status + `"}}}`
}

func azEvals(rows ...string) core.Result {
	return core.Result{Stdout: `{"count":` + string(rune('0'+len(rows))) + `,"value":[` + strings.Join(rows, ",") + `]}`}
}

func azStatus(state string, iteration int) string {
	it := ""
	if iteration > 0 {
		it = `,"iterationId":` + string(rune('0'+iteration))
	}
	return `{"id":1,"state":"` + state + `","context":{"genre":"ci","name":"unit"}` + it + `}`
}

func azStatuses(rows ...string) core.Result {
	return core.Result{Stdout: `{"count":` + string(rune('0'+len(rows))) + `,"value":[` + strings.Join(rows, ",") + `]}`}
}

// azHealthy is every read of a clean, open, mergeable pull request.
func azHealthy() *bbCommander {
	return &bbCommander{routes: map[string]core.Result{
		azPullRoute:    {Stdout: azPullJSON("active", "succeeded", false, azHead)},
		azIterRoute:    azIterations(azHead),
		azStatusRoute:  azStatuses(),
		azEvalRoute:    azEvals(),
		azThreadsRoute: {Stdout: `{"count":0,"value":[]}`},
	}}
}

func writeAzureReadyBundle(t *testing.T) {
	t.Helper()
	_, rs := complianceResolved(t)
	rs.Outcomes = []config.CheckObservation{{
		Check: "head-current", Group: rs.Resolved.Plan.Groups[0].ID, Head: azHead, Passed: true,
	}}
	bundle := writeReadyBundle(t, rs)
	write(t, filepath.Join(bundle, "PR.json"), `{"provider":"azure","number":5201,"head_sha":"`+azHead+`","state":"open"}`)
	write(t, filepath.Join(bundle, "findings.json"), `[]`)
}

func runAzureReady(t *testing.T, cmdr core.Commander, env map[string]string, repo string) (*readycore.Response, *core.RefusalError) {
	t.Helper()
	writeAzureReadyBundle(t)
	req := &readycore.Request{Check: true}
	req.ReadRequest = core.ReadRequest{Runtime: &core.Runtime{Commander: cmdr, Env: env}, Repo: repo, Pr: "5201"}
	return readycore.Run(context.Background(), req)
}

func mustAzureReady(t *testing.T, cmdr core.Commander) *readycore.Response {
	t.Helper()
	resp, ref := runAzureReady(t, cmdr, azEnv(), "acme/app")
	if ref != nil {
		t.Fatalf("ready refusal: %v", ref)
	}
	return resp
}

func TestReadyAzureClean(t *testing.T) {
	resp := mustAzureReady(t, azHealthy())
	if !resp.Ready || len(resp.Data.Blockers) != 0 || resp.Data.MergeState != "CLEAN" || resp.Data.Mergeable != "MERGEABLE" {
		t.Fatalf("ready %v, %+v, %s/%s", resp.Ready, resp.Data.Blockers, resp.Data.Mergeable, resp.Data.MergeState)
	}
	if resp.Data.CI.Total != 0 || resp.Data.State != "OPEN" || resp.Data.ThreadsOpen != 0 {
		t.Errorf("data = %+v", resp.Data)
	}
}

// TestReadyAzureMergeability pins the merge fold: a clean merge and a conflict
// are answers, a policy rejection is a merge state, and a merge still being
// computed or one that failed blocks as unknown on a pull request that is not a
// draft.
func TestReadyAzureMergeability(t *testing.T) {
	for _, tc := range []struct {
		name, status, merge, kinds, mergeable, state string
		draft                                        bool
	}{
		{name: "succeeded", status: "active", merge: "succeeded", mergeable: "MERGEABLE", state: "CLEAN"},
		{name: "conflicts", status: "active", merge: "conflicts", kinds: "conflict", mergeable: "CONFLICTING", state: "UNKNOWN"},
		{name: "rejected by policy", status: "active", merge: "rejectedByPolicy", mergeable: "UNKNOWN", state: "BLOCKED"},
		{name: "queued", status: "active", merge: "queued", kinds: "signal-unknown,signal-unknown", mergeable: "UNKNOWN", state: "UNKNOWN"},
		{name: "failure", status: "active", merge: "failure", kinds: "signal-unknown", mergeable: "UNKNOWN", state: "UNKNOWN"},
		{name: "draft", status: "active", merge: "queued", draft: true, kinds: "signal-unknown,draft", mergeable: "UNKNOWN", state: "UNKNOWN"},
		{name: "abandoned", status: "abandoned", merge: "failure", mergeable: "UNKNOWN", state: "UNKNOWN"},
	} {
		cmdr := azHealthy()
		cmdr.routes[azPullRoute] = core.Result{Stdout: azPullJSON(tc.status, tc.merge, tc.draft, azHead)}
		resp := mustAzureReady(t, cmdr)
		if got := blockerKinds(resp.Data.Blockers); got != tc.kinds || resp.Data.Mergeable != tc.mergeable || resp.Data.MergeState != tc.state {
			t.Errorf("%s: blockers %q mergeable %s/%s, want %q %s/%s", tc.name, got, resp.Data.Mergeable, resp.Data.MergeState,
				tc.kinds, tc.mergeable, tc.state)
		}
	}
}

func TestReadyAzureStates(t *testing.T) {
	for status, state := range map[string]string{"completed": "MERGED", "abandoned": "CLOSED"} {
		cmdr := azHealthy()
		cmdr.routes[azPullRoute] = core.Result{Stdout: azPullJSON(status, "succeeded", false, azHead)}
		if resp := mustAzureReady(t, cmdr); resp.Ready || resp.Data.State != state {
			t.Errorf("%s: ready %v, state %q", status, resp.Ready, resp.Data.State)
		}
	}
}

// TestReadyAzureRefusesAShapelessPull: a read that names no state Azure defines
// is no read, never an open pull request.
func TestReadyAzureRefusesAShapelessPull(t *testing.T) {
	for _, answer := range []string{``, `{}`, `[]`, `null`, `{"status":"weird"}`, `{"mergeStatus":"succeeded"}`} {
		cmdr := azHealthy()
		cmdr.routes[azPullRoute] = core.Result{Stdout: answer}
		if resp, ref := runAzureReady(t, cmdr, azEnv(), "acme/app"); ref == nil || ref.Code != "pr-read-failed" {
			t.Errorf("%q: answered %v, %v", answer, resp, ref)
		}
	}
	cmdr := azHealthy()
	cmdr.routes[azPullRoute] = core.Result{Stderr: "HTTP 404", ExitCode: 1}
	if _, ref := runAzureReady(t, cmdr, azEnv(), "acme/app"); ref == nil || ref.Code != "pr-read-failed" {
		t.Errorf("a failed read answered %v", ref)
	}
}

// TestReadyAzureCI pins the CI rule (Q4 and Q5): every blocking, enabled policy
// but the known review ones is a CI row, an unrecognized type is one too, an
// approved build with no head-tied status is unknown, and a read that did not
// answer blocks as unknown. An empty answer is no CI blocker.
func TestReadyAzureCI(t *testing.T) {
	for _, tc := range []struct {
		name, kinds    string
		evals, statuss core.Result
		failing, total int
	}{
		{name: "no policy", evals: azEvals(), statuss: azStatuses()},
		{name: "review policies are not CI", evals: azEvals(azEval(azMinRev, "rejected")), statuss: azStatuses()},
		{name: "rejected build", evals: azEvals(azEval(azBuild, "rejected")), statuss: azStatuses(), kinds: "ci-failing", failing: 1, total: 1},
		{name: "unrecognized type fails closed", evals: azEvals(azEval("deadbeef", "rejected")), statuss: azStatuses(), kinds: "ci-failing", failing: 1, total: 1},
		{name: "running", evals: azEvals(azEval("deadbeef", "running")), statuss: azStatuses(), total: 1},
		{name: "approved other policy", evals: azEvals(azEval("deadbeef", "approved")), statuss: azStatuses(), total: 1},
		{name: "approved build with no status", evals: azEvals(azEval(azBuild, "approved")), statuss: azStatuses(), kinds: "signal-unknown"},
		{
			name: "approved build tied by a status", evals: azEvals(azEval(azBuild, "approved")),
			statuss: azStatuses(azStatus("succeeded", 3)), total: 2,
		},
		{name: "failed status", evals: azEvals(), statuss: azStatuses(azStatus("failed", 3)), kinds: "ci-failing", failing: 1, total: 1},
		{name: "success with no iteration", evals: azEvals(), statuss: azStatuses(azStatus("succeeded", 0)), kinds: "signal-unknown"},
		{name: "older iteration is ignored", evals: azEvals(), statuss: azStatuses(azStatus("failed", 2))},
		{name: "unknown status state", evals: azEvals(), statuss: azStatuses(azStatus("weird", 3)), kinds: "signal-unknown"},
		{name: "failed policy read", evals: core.Result{Stderr: "HTTP 500", ExitCode: 1}, statuss: azStatuses(), kinds: "signal-unknown"},
		{name: "failed status read", evals: azEvals(), statuss: core.Result{Stderr: "HTTP 500", ExitCode: 1}, kinds: "signal-unknown"},
		{name: "policy answer with a token", evals: core.Result{Stdout: `{"continuationToken":"x","value":[]}`}, statuss: azStatuses(), kinds: "signal-unknown"},
		{name: "policy answer with no list", evals: core.Result{Stdout: `{}`}, statuss: azStatuses(), kinds: "signal-unknown"},
		{name: "policy answer cut short", evals: core.Result{Stdout: `{"count":4,"value":[]}`}, statuss: azStatuses(), kinds: "signal-unknown"},
		{name: "policy answer empty", evals: core.Result{}, statuss: azStatuses(), kinds: "signal-unknown"},
	} {
		cmdr := azHealthy()
		cmdr.routes[azEvalRoute], cmdr.routes[azStatusRoute] = tc.evals, tc.statuss
		resp := mustAzureReady(t, cmdr)
		if blockerKinds(resp.Data.Blockers) != tc.kinds || resp.Data.CI.Failing != tc.failing || resp.Data.CI.Total != tc.total || resp.Ready != (tc.kinds == "") {
			t.Errorf("%s: ready %v, blockers %q, ci %+v", tc.name, resp.Ready, blockerKinds(resp.Data.Blockers), resp.Data.CI)
		}
	}
}

// TestReadyAzureNamesNoHeadWhileItMoves: a head that is not the newest
// iteration's source is a pull request in motion, so CI cannot be tied to it.
func TestReadyAzureNamesNoHeadWhileItMoves(t *testing.T) {
	cmdr := azHealthy()
	cmdr.routes[azIterRoute] = azIterations(azOther)
	resp := mustAzureReady(t, cmdr)
	if resp.Ready || blockerKinds(resp.Data.Blockers) != "signal-unknown" {
		t.Fatalf("ready %v, blockers %q; want a signal-unknown blocker", resp.Ready, blockerKinds(resp.Data.Blockers))
	}
	for _, route := range []string{azStatusRoute, azEvalRoute} {
		if strings.Contains(strings.Join(cmdr.calls, "\n"), route) {
			t.Errorf("read %q for a head that could not be named", route)
		}
	}
}

// TestReadyAzureReadsTheIterationsOnce: the head and its CI tie share one
// iteration read.
func TestReadyAzureReadsTheIterationsOnce(t *testing.T) {
	cmdr := azHealthy()
	mustAzureReady(t, cmdr)
	if got := slices.Index(cmdr.calls, azIterRoute); got < 0 || slices.Index(cmdr.calls[got+1:], azIterRoute) >= 0 {
		t.Fatalf("iterations read in %q, want exactly once", cmdr.calls)
	}
}

// TestReadyAzureRefusesAnUnreadableThreadRead: a thread list that cannot be
// read is a refusal, never zero open threads.
func TestReadyAzureRefusesAnUnreadableThreadRead(t *testing.T) {
	for name, answer := range map[string]core.Result{
		"failed": {Stderr: "boom", ExitCode: 1}, "no list": {Stdout: `{}`}, "empty": {}, "count short": {Stdout: `{"count":2,"value":[]}`},
		"truncated": {Stdout: `{"count":0,"value":[]}`, StdoutTruncated: true},
	} {
		cmdr := azHealthy()
		cmdr.routes[azThreadsRoute] = answer
		if resp, ref := runAzureReady(t, cmdr, azEnv(), "acme/app"); ref == nil || ref.Code != "threads-failed" {
			t.Errorf("%s: answered %v, %v", name, resp, ref)
		}
	}
}

func TestReadyAzureRefusesABadTargetBeforeAnyRead(t *testing.T) {
	for _, tc := range []struct {
		env              map[string]string
		name, repo, code string
	}{
		{name: "no environment", repo: "acme/app", code: "auth-missing", env: map[string]string{}},
		{env: map[string]string{"AZURE_DEVOPS_ORG": "https://evil.example.com/acme"}, name: "org off the allowlist", repo: "acme/app", code: "bad-target"},
		{env: azEnv(), name: "dotted repo", repo: "acme/..", code: "bad-target"},
		{env: azEnv(), name: "no project", repo: "app", code: "bad-target"},
		{env: azEnv(), name: "extra segment", repo: "acme/app/x", code: "bad-target"},
	} {
		cmdr := azHealthy()
		_, ref := runAzureReady(t, cmdr, tc.env, tc.repo)
		if ref == nil || ref.Code != tc.code || len(cmdr.calls) != 0 {
			t.Errorf("%s: ref %v after %d call(s), want %s", tc.name, ref, len(cmdr.calls), tc.code)
		}
	}
}
