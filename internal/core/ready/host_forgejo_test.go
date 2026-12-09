package readycore_test

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	readycore "github.com/stainless-code/verdict/internal/core/ready"
)

const (
	fjHead  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	fjOther = "cccccccccccccccccccccccccccccccccccccccc"
	fjAPI   = "https://forgejo.invalid/api/v1/repos/acme/app"
	fjPull  = fjAPI + "/pulls/5201"
	fjRead  = "curl --config - -sf "

	fjPullRoute     = fjRead + fjPull
	fjStatusRoute   = fjRead + "-i " + fjAPI + "/commits/" + fjHead + "/status?limit=50&page=1"
	fjReviewsRoute  = fjRead + "-i " + fjPull + "/reviews?limit=50&page=1"
	fjCommentsRoute = fjRead + fjPull + "/reviews/301/comments"
)

func fjEnv() map[string]string {
	return map[string]string{"FORGEJO_HOST": "https://forgejo.invalid", "FORGEJO_TOKEN": "tok"}
}

// fjPullJSON is one pull request in Forgejo's shape; mergeable is the literal
// JSON value, so a test can send null or leave a field out.
func fjPullJSON(state string, merged, draft bool, mergeable string) string {
	return `{"state":"` + state + `","merged":` + strconv.FormatBool(merged) + `,"draft":` + strconv.FormatBool(draft) +
		`,"mergeable":` + mergeable + `,"body":"` + gitlabLongDescription + `","user":{"login":"mate"},"head":{"sha":"` + fjHead + `"}}`
}

func fjStatuses(rows ...string) core.Result {
	if len(rows) == 0 {
		return core.Result{Stdout: "HTTP/2 200 \r\n\r\n{}"}
	}
	return core.Result{Stdout: "HTTP/2 200 \r\nX-Total-Count: " + strconv.Itoa(len(rows)) + "\r\n\r\n" +
		`{"total_count":` + strconv.Itoa(len(rows)) + `,"statuses":[` + strings.Join(rows, ",") + `]}`}
}

func fjStatus(name, state string) string {
	return `{"context":"` + name + `","status":"` + state + `"}`
}

func fjReviews(rows string, total int) core.Result {
	return core.Result{Stdout: "HTTP/2 200 \r\nX-Total-Count: " + strconv.Itoa(total) + "\r\n\r\n" + rows}
}

// fjHealthy is every read of a clean, open, mergeable pull request.
func fjHealthy() *bbCommander {
	return &bbCommander{routes: map[string]core.Result{
		fjPullRoute:    {Stdout: fjPullJSON("open", false, false, "true")},
		fjStatusRoute:  fjStatuses(fjStatus("build", "success")),
		fjReviewsRoute: fjReviews(`[]`, 0),
	}}
}

func writeForgejoReadyBundle(t *testing.T) {
	t.Helper()
	_, rs := complianceResolved(t)
	rs.Outcomes = []config.CheckObservation{{
		Check: "head-current", Group: rs.Resolved.Plan.Groups[0].ID, Head: fjHead, Passed: true,
	}}
	bundle := writeReadyBundle(t, rs)
	write(t, filepath.Join(bundle, "PR.json"),
		`{"provider":"forgejo","number":5201,"head_sha":"`+fjHead+`","state":"open"}`)
	write(t, filepath.Join(bundle, "findings.json"), `[]`)
}

func runForgejoReady(t *testing.T, cmdr core.Commander, env map[string]string, repo string) (*readycore.Response, *core.RefusalError) {
	t.Helper()
	writeForgejoReadyBundle(t)
	req := &readycore.Request{Check: true}
	req.ReadRequest = core.ReadRequest{Runtime: &core.Runtime{Commander: cmdr, Env: env}, Repo: repo, Pr: "5201"}
	return readycore.Run(context.Background(), req)
}

func mustForgejoReady(t *testing.T, cmdr core.Commander) *readycore.Response {
	t.Helper()
	resp, ref := runForgejoReady(t, cmdr, fjEnv(), "acme/app")
	if ref != nil {
		t.Fatalf("ready refusal: %v", ref)
	}
	return resp
}

func TestReadyForgejoClean(t *testing.T) {
	resp := mustForgejoReady(t, fjHealthy())
	if !resp.Ready || len(resp.Data.Blockers) != 0 || resp.Data.MergeState != "CLEAN" || resp.Data.Mergeable != "MERGEABLE" {
		t.Fatalf("ready %v, %+v, %s/%s", resp.Ready, resp.Data.Blockers, resp.Data.Mergeable, resp.Data.MergeState)
	}
	if resp.Data.CI.Total != 1 || resp.Data.CI.Failing != 0 || resp.Data.State != "OPEN" || resp.Data.ThreadsOpen != 0 {
		t.Errorf("data = %+v", resp.Data)
	}
}

// TestReadyForgejoMergeability pins the Q3 rule: the host's `false` is a
// conflict, a check still running, or a failed check alike, so on a pull
// request that is not a draft it blocks as unknown and is never read as the
// absence of a conflict.
func TestReadyForgejoMergeability(t *testing.T) {
	for _, tc := range []struct {
		name, pull, kinds, mergeable string
	}{
		{name: "mergeable", pull: fjPullJSON("open", false, false, "true"), mergeable: "MERGEABLE"},
		{name: "not mergeable", pull: fjPullJSON("open", false, false, "false"), kinds: "signal-unknown", mergeable: "UNKNOWN"},
		{name: "no answer", pull: fjPullJSON("open", false, false, "null"), kinds: "signal-unknown", mergeable: "UNKNOWN"},
		{name: "draft", pull: fjPullJSON("open", false, true, "false"), kinds: "draft", mergeable: "UNKNOWN"},
		{name: "closed", pull: fjPullJSON("closed", false, false, "false"), mergeable: "UNKNOWN"},
		{name: "merged", pull: fjPullJSON("closed", true, false, "false"), mergeable: "UNKNOWN"},
	} {
		cmdr := fjHealthy()
		cmdr.routes[fjPullRoute] = core.Result{Stdout: tc.pull}
		resp := mustForgejoReady(t, cmdr)
		if got := blockerKinds(resp.Data.Blockers); got != tc.kinds || resp.Data.Mergeable != tc.mergeable {
			t.Errorf("%s: blockers %q mergeable %s, want %q %s", tc.name, got, resp.Data.Mergeable, tc.kinds, tc.mergeable)
		}
		if tc.kinds != "" && resp.Ready {
			t.Errorf("%s: ready despite %q", tc.name, tc.kinds)
		}
	}
}

func TestReadyForgejoStates(t *testing.T) {
	for _, tc := range []struct {
		pull, state string
	}{
		{fjPullJSON("closed", true, false, "true"), "MERGED"},
		{fjPullJSON("closed", false, false, "false"), "CLOSED"},
	} {
		cmdr := fjHealthy()
		cmdr.routes[fjPullRoute] = core.Result{Stdout: tc.pull}
		if resp := mustForgejoReady(t, cmdr); resp.Ready || resp.Data.State != tc.state {
			t.Errorf("%s: ready %v, state %q", tc.state, resp.Ready, resp.Data.State)
		}
	}
}

// TestReadyForgejoRefusesAShapelessPull: a read that names no state, draft
// flag, or head is no read, never an open pull request that is not a draft.
func TestReadyForgejoRefusesAShapelessPull(t *testing.T) {
	for _, answer := range []string{
		``, `{}`, `[]`, `null`, `{"state":"open"}`, `{"state":"open","merged":false,"draft":false}`,
		`{"state":"weird","merged":false,"draft":false,"head":{"sha":"` + fjHead + `"}}`,
		`{"state":"open","merged":false,"draft":"false","head":{"sha":"` + fjHead + `"}}`,
		`{"state":"open","merged":false,"draft":false,"head":{"sha":"abc"}}`,
	} {
		cmdr := fjHealthy()
		cmdr.routes[fjPullRoute] = core.Result{Stdout: answer}
		if resp, ref := runForgejoReady(t, cmdr, fjEnv(), "acme/app"); ref == nil || ref.Code != "pr-read-failed" {
			t.Errorf("%q: answered %v, %v", answer, resp, ref)
		}
	}
	cmdr := fjHealthy()
	cmdr.routes[fjPullRoute] = core.Result{Stderr: "HTTP 404", ExitCode: 1}
	if _, ref := runForgejoReady(t, cmdr, fjEnv(), "acme/app"); ref == nil || ref.Code != "pr-read-failed" {
		t.Errorf("a failed read answered %v", ref)
	}
}

// TestReadyForgejoCI pins the status rule (Q6 and the empty case): warning
// fails, a state outside the host's vocabulary and a read that did not answer
// block as unknown, and a head with no status is no CI blocker.
func TestReadyForgejoCI(t *testing.T) {
	for _, tc := range []struct {
		name, kinds    string
		statuses       core.Result
		failing, total int
	}{
		{name: "failure", statuses: fjStatuses(fjStatus("lint", "failure"), fjStatus("build", "success")), kinds: "ci-failing", failing: 1, total: 2},
		{name: "error", statuses: fjStatuses(fjStatus("lint", "error")), kinds: "ci-failing", failing: 1, total: 1},
		{name: "warning", statuses: fjStatuses(fjStatus("lint", "warning")), kinds: "ci-failing", failing: 1, total: 1},
		{name: "pending", statuses: fjStatuses(fjStatus("lint", "pending")), total: 1},
		{name: "skipped", statuses: fjStatuses(fjStatus("lint", "skipped")), total: 1},
		{name: "empty answer", statuses: fjStatuses()},
		{name: "empty answer with a zero count", statuses: core.Result{Stdout: "HTTP/2 200 \r\n\r\n{\"total_count\":0,\"statuses\":[]}"}},
		{name: "null answer", statuses: core.Result{Stdout: "HTTP/2 200 \r\n\r\nnull"}, kinds: "signal-unknown"},
		{name: "claims statuses it does not carry", statuses: core.Result{Stdout: "HTTP/2 200 \r\n\r\n{\"total_count\":3,\"statuses\":[]}"}, kinds: "signal-unknown"},
		{name: "failure before an unknown state", statuses: fjStatuses(fjStatus("lint", "failure"), fjStatus("build", "weird")), kinds: "signal-unknown"},
		{name: "unknown state", statuses: fjStatuses(fjStatus("lint", "weird")), kinds: "signal-unknown"},
		{name: "failed read", statuses: core.Result{Stderr: "HTTP 500", ExitCode: 1}, kinds: "signal-unknown"},
		{name: "rows without a total", statuses: core.Result{Stdout: "HTTP/2 200 \r\n\r\n{\"statuses\":[" + fjStatus("a", "success") + "]}"}, kinds: "signal-unknown"},
		{name: "proxied refusal", statuses: core.Result{Stdout: fjTunnel + "HTTP/2 403 \r\n\r\n{\"message\":\"no\"}"}, kinds: "signal-unknown"},
		{name: "proxied answer", statuses: core.Result{Stdout: fjTunnel + fjStatuses(fjStatus("a", "success")).Stdout}, total: 1},
	} {
		cmdr := fjHealthy()
		cmdr.routes[fjStatusRoute] = tc.statuses
		resp := mustForgejoReady(t, cmdr)
		if blockerKinds(resp.Data.Blockers) != tc.kinds || resp.Data.CI.Failing != tc.failing || resp.Data.CI.Total != tc.total || resp.Ready != (tc.kinds == "") {
			t.Errorf("%s: ready %v, blockers %q, ci %+v", tc.name, resp.Ready, blockerKinds(resp.Data.Blockers), resp.Data.CI)
		}
	}
}

const fjTunnel = "HTTP/1.1 200 Connection established\r\n\r\n"

// TestReadyForgejoCountsAConversationOnce pins the grouping: a reply is not a
// second open thread, and a resolved conversation is none.
func TestReadyForgejoCountsAConversationOnce(t *testing.T) {
	comments := func(resolver string) core.Result {
		return core.Result{Stdout: `[{"id":11,"pull_request_review_id":301,"path":"a.go","position":3,"user":{"login":"rev"},` +
			`"created_at":"2026-01-01T00:00:00Z","resolver":` + resolver + `},` +
			`{"id":12,"pull_request_review_id":301,"path":"a.go","position":3,"user":{"login":"mate"},"created_at":"2026-01-02T00:00:00Z","resolver":null}]`}
	}
	for resolver, open := range map[string]int{"null": 1, `{"login":"mate"}`: 0} {
		cmdr := fjHealthy()
		cmdr.routes[fjReviewsRoute] = fjReviews(`[{"id":301,"state":"COMMENT"}]`, 1)
		cmdr.routes[fjCommentsRoute] = comments(resolver)
		resp := mustForgejoReady(t, cmdr)
		if resp.Data.ThreadsOpen != open {
			t.Errorf("resolver %s: %d open thread(s), want %d", resolver, resp.Data.ThreadsOpen, open)
		}
	}
}

// TestReadyForgejoRefusesAnUnreadableThreadRead: a review list or a comment
// list that cannot be read is a refusal, never zero open threads.
func TestReadyForgejoRefusesAnUnreadableThreadRead(t *testing.T) {
	for name, set := range map[string]func(*bbCommander){
		"no total":    func(c *bbCommander) { c.routes[fjReviewsRoute] = core.Result{Stdout: "HTTP/2 200 \r\n\r\n[]"} },
		"failed list": func(c *bbCommander) { c.routes[fjReviewsRoute] = core.Result{Stderr: "boom", ExitCode: 1} },
		"proxied 403": func(c *bbCommander) {
			c.routes[fjReviewsRoute] = core.Result{Stdout: fjTunnel + "HTTP/2 403 \r\nX-Total-Count: 0\r\n\r\n[]"}
		},
		"bad comments": func(c *bbCommander) {
			c.routes[fjReviewsRoute] = fjReviews(`[{"id":301,"state":"COMMENT"}]`, 1)
			c.routes[fjCommentsRoute] = core.Result{Stdout: `{}`}
		},
	} {
		cmdr := fjHealthy()
		set(cmdr)
		if resp, ref := runForgejoReady(t, cmdr, fjEnv(), "acme/app"); ref == nil || ref.Code != "threads-failed" {
			t.Errorf("%s: answered %v, %v", name, resp, ref)
		}
	}
}

func TestReadyForgejoRefusesABadTargetBeforeAnyRead(t *testing.T) {
	for _, tc := range []struct {
		env              map[string]string
		name, repo, code string
	}{
		{name: "no environment", repo: "acme/app", code: "auth-missing", env: map[string]string{}},
		{env: fjEnv(), name: "dotted repo", repo: "acme/..", code: "bad-target"},
		{env: fjEnv(), name: "extra segment", repo: "acme/app/x", code: "bad-target"},
	} {
		cmdr := fjHealthy()
		_, ref := runForgejoReady(t, cmdr, tc.env, tc.repo)
		if ref == nil || ref.Code != tc.code || len(cmdr.calls) != 0 {
			t.Errorf("%s: ref %v after %d call(s), want %s", tc.name, ref, len(cmdr.calls), tc.code)
		}
	}
}

func TestReadyForgejoReadsOnlyTheHeadsStatuses(t *testing.T) {
	cmdr := fjHealthy()
	resp := mustForgejoReady(t, cmdr)
	if !slices.Contains(cmdr.calls, fjStatusRoute) || resp.Data.CI.Total != 1 {
		t.Fatalf("calls = %q", cmdr.calls)
	}
	if strings.Contains(strings.Join(cmdr.calls, "\n"), fjOther) {
		t.Errorf("read statuses of another commit: %q", cmdr.calls)
	}
}
