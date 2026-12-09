package readycore

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

const (
	waHead    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	waOrg     = "https://dev.azure.com/acme"
	waBase    = waOrg + "/acme/_apis/git/repositories/app/pullRequests/7"
	waRead    = "az rest --method get --resource 499b84ac-1321-427f-aa17-267ca6975798 --url "
	waProject = "8d5b0f1e-3a77-4c0e-9d3b-0a1b2c3d4e5f"
	waBuild   = "0609b952-1397-4640-95ec-e00a01b2c241"

	waPullRoute      = waRead + waBase + "?api-version=7.1"
	waIterRoute      = waRead + waBase + "/iterations?api-version=7.1"
	waStatusRoute    = waRead + waBase + "/statuses?api-version=7.1"
	waReviewersRoute = waRead + waBase + "/reviewers?api-version=7.1"
	waThreadsRoute   = waRead + waBase + "/threads?api-version=7.1"
	waEvalRoute      = waRead + waOrg + "/acme/_apis/policy/evaluations?artifactId=" +
		"vstfs%3A%2F%2F%2FCodeReview%2FCodeReviewId%2F" + waProject + "%2F7&$top=101&api-version=7.1-preview.1"
)

// azureWaitHost answers exact argv lines; any other argv fails and is
// recorded, so a stray call is visible.
type azureWaitHost struct {
	routes map[string]core.Result
	calls  []string
}

func (*azureWaitHost) LookPath(string) error { return nil }

func (h *azureWaitHost) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	line := strings.Join(cmd.Argv, " ")
	h.calls = append(h.calls, line)
	if res, ok := h.routes[line]; ok {
		return res, nil
	}
	return core.Result{Stderr: "unrouted", ExitCode: 1}, nil
}

func (h *azureWaitHost) set(route string, res core.Result) *azureWaitHost {
	h.routes[route] = res
	return h
}

func waPullDoc(status, merge string) string {
	return `{"status":"` + status + `","mergeStatus":"` + merge + `","isDraft":false,` +
		`"lastMergeSourceCommit":{"commitId":"` + waHead + `"},"repository":{"project":{"id":"` + waProject + `"}}}`
}

func waList(rows ...string) core.Result {
	return core.Result{Stdout: `{"value":[` + strings.Join(rows, ",") + `]}`}
}

func waStatus(state, iteration string) string {
	it := ""
	if iteration != "" {
		it = `,"iterationId":` + iteration
	}
	return `{"id":1,"state":"` + state + `","context":{"genre":"ci","name":"lint"}` + it + `}`
}

func waEval(typeID, status string) string {
	return `{"status":"` + status + `","configuration":{"isEnabled":true,"isBlocking":true,"isDeleted":false,` +
		`"type":{"id":"` + typeID + `"},"settings":{"displayName":"gate"}}}`
}

func waHost() *azureWaitHost {
	return &azureWaitHost{routes: map[string]core.Result{
		waPullRoute:   {Stdout: waPullDoc("active", "succeeded")},
		waIterRoute:   {Stdout: `{"value":[{"id":3,"sourceRefCommit":{"commitId":"` + waHead + `"}}]}`},
		waStatusRoute: waList(), waEvalRoute: waList(), waReviewersRoute: waList(), waThreadsRoute: waList(),
	}}
}

func readAzureWait(host *azureWaitHost, until string) (*WaitSnapshot, error) {
	req := &core.ReadRequest{
		Repo: "acme/app", Pr: "7",
		Runtime: &core.Runtime{Commander: host, Env: map[string]string{"AZURE_DEVOPS_ORG": waOrg}},
	}
	return (&WaitProbe{}).Read(context.Background(), req, "azure", until)
}

// TestWaitAzureReadsTheIterationsOnce: one observation reads the newest
// iteration once for both the head and the checks tied to it.
func TestWaitAzureReadsTheIterationsOnce(t *testing.T) {
	t.Parallel()
	host := waHost()
	if _, err := readAzureWait(host, untilChecksGreen); err != nil {
		t.Fatal(err)
	}
	first := slices.Index(host.calls, waIterRoute)
	if first < 0 || slices.Index(host.calls[first+1:], waIterRoute) >= 0 {
		t.Fatalf("iterations read in %q, want exactly once", host.calls)
	}
}

func TestWaitAzureStates(t *testing.T) {
	t.Parallel()
	for status, want := range map[string]string{"active": "OPEN", "completed": "MERGED", "abandoned": "CLOSED"} {
		host := waHost().set(waPullRoute, core.Result{Stdout: waPullDoc(status, "succeeded")})
		snap, err := readAzureWait(host, untilMerged)
		if err != nil || snap.State != want || snap.Head != waHead {
			t.Errorf("%s: %+v, %v", status, snap, err)
		}
	}
}

func TestWaitAzureChecks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                string
		evals, statuses     []string
		known, done, passed bool
	}{
		{name: "none"},
		{name: "running", evals: []string{waEval("x", "running")}, known: true},
		{name: "green", evals: []string{waEval("x", "approved")}, known: true, done: true, passed: true},
		{name: "failed", evals: []string{waEval("x", "rejected"), waEval("y", "approved")}, known: true, done: true},
		{name: "broken", evals: []string{waEval("x", "broken")}, known: true, done: true},
		{name: "queued among green", evals: []string{waEval("x", "approved"), waEval("y", "queued")}, known: true},
		{name: "failed status", statuses: []string{waStatus("failed", "3")}, known: true, done: true},
		{name: "green status", statuses: []string{waStatus("succeeded", "3")}, known: true, done: true, passed: true},
		{name: "success with no iteration is not known", statuses: []string{waStatus("succeeded", "")}},
		{name: "approved build with no status is not known", evals: []string{waEval(waBuild, "approved")}},
		{
			name: "approved build tied by a status", evals: []string{waEval(waBuild, "approved")},
			statuses: []string{waStatus("succeeded", "3")}, known: true, done: true, passed: true,
		},
		{name: "unknown evaluation status", evals: []string{waEval("x", "weird")}},
	} {
		host := waHost().set(waEvalRoute, waList(tc.evals...)).set(waStatusRoute, waList(tc.statuses...))
		snap, err := readAzureWait(host, untilChecksGreen)
		if err != nil || snap.ChecksKnown != tc.known || snap.ChecksDone != tc.done || snap.ChecksGreen != (tc.passed && tc.done) {
			t.Errorf("%s: %+v, %v", tc.name, snap, err)
		}
	}
}

// TestWaitAzureChecksStayUnknownWhileTheMergeIsComputed: a pull request whose
// merge is still being computed has checks nobody can tie to its head, which is
// not a reason to refuse the wait.
func TestWaitAzureChecksStayUnknownWhileTheMergeIsComputed(t *testing.T) {
	t.Parallel()
	host := waHost().set(waPullRoute, core.Result{Stdout: waPullDoc("active", "queued")}).
		set(waEvalRoute, waList(waEval("x", "approved")))
	snap, err := readAzureWait(host, untilChecksGreen)
	if err != nil || snap.ChecksKnown || snap.ChecksGreen || snap.ChecksDone {
		t.Fatalf("%+v, %v", snap, err)
	}
}

func TestWaitAzureNeedsAHeadItCanName(t *testing.T) {
	t.Parallel()
	host := waHost().set(waIterRoute, core.Result{
		Stdout: `{"value":[{"id":4,"sourceRefCommit":{"commitId":"cccccccccccccccccccccccccccccccccccccccc"}}]}`,
	})
	if snap, err := readAzureWait(host, untilMerged); err == nil {
		t.Fatalf("a head that is not the newest iteration's source was observed: %+v", snap)
	}
}

// TestWaitAzureUnreadChecks: a check read that failed is never green or done,
// and refuses where the wait is on it.
func TestWaitAzureUnreadChecks(t *testing.T) {
	t.Parallel()
	for _, answer := range []core.Result{
		{Stderr: "HTTP 502", ExitCode: 1},
		{Stdout: ``},
		{Stdout: `{}`},
		{Stdout: `{"continuationToken":"x","value":[]}`},
		{Stdout: `{"count":3,"value":[]}`},
		{Stdout: `{"value":[]}`, StdoutTruncated: true},
	} {
		checkAzureUnreadChecks(t, answer)
	}
}

func checkAzureUnreadChecks(t *testing.T, answer core.Result) {
	t.Helper()
	for _, until := range []string{untilChecksGreen, untilChecksDone} {
		if snap, err := readAzureWait(waHost().set(waEvalRoute, answer), until); err == nil {
			t.Errorf("%+v under %s observed %+v", answer, until, snap)
		}
	}
	snap, err := readAzureWait(waHost().set(waEvalRoute, answer), untilMerged)
	if err != nil || snap.ChecksKnown || snap.ChecksGreen || snap.ChecksDone {
		t.Errorf("%+v under merged: %+v, %v", answer, snap, err)
	}
}

func TestWaitAzureRefusesAShapelessPull(t *testing.T) {
	t.Parallel()
	for _, answer := range []string{``, `{}`, `[]`, `{"status":"weird"}`, `{"mergeStatus":"succeeded"}`} {
		if snap, err := readAzureWait(waHost().set(waPullRoute, core.Result{Stdout: answer}), untilMerged); err == nil {
			t.Errorf("%q observed %+v", answer, snap)
		}
	}
}

func waThread(id, status, comments string) string {
	return `{"id":` + id + `,"status":"` + status + `","threadContext":{"filePath":"/a.go"},"comments":[` + comments + `]}`
}

const waComment = `{"id":1,"content":"x","author":{"id":"u"}}`

func waReviewBase() *azureWaitHost {
	return waHost().
		set(waReviewersRoute, core.Result{Stdout: `{"value":[{"id":"r2","vote":-5},{"id":"r1","vote":10}]}`}).
		set(waThreadsRoute, waList(waThread("2", "fixed", waComment), waThread("1", "active", waComment)))
}

func TestWaitAzureReviewSignal(t *testing.T) {
	t.Parallel()
	snap, err := readAzureWait(waReviewBase(), untilReviewChanged)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Reviews != `[{"id":"r1","vote":"10"},{"id":"r2","vote":"-5"}]` {
		t.Errorf("reviews = %s", snap.Reviews)
	}
	if snap.Threads != `[{"deleted":0,"id":"1","notes":1,"resolved":false},{"deleted":0,"id":"2","notes":1,"resolved":true}]` {
		t.Errorf("threads = %s", snap.Threads)
	}
}

// TestWaitAzureReviewSignalSeesADeletedReply: a soft-deleted reply stays in the
// comment list, so the total does not move; the signal must, and a reply added
// beside it must still be seen.
func TestWaitAzureReviewSignalSeesADeletedReply(t *testing.T) {
	t.Parallel()
	reply := func(deleted string) string {
		return waComment + `,{"id":2,"content":"y","isDeleted":` + deleted + `,"author":{"id":"v"}}`
	}
	threads := func(comments string) *azureWaitHost {
		return waReviewBase().set(waThreadsRoute, waList(waThread("2", "fixed", waComment), waThread("1", "active", comments)))
	}
	signal := func(host *azureWaitHost) string {
		snap, err := readAzureWait(host, untilReviewChanged)
		if err != nil {
			t.Fatal(err)
		}
		return snap.Reviews + snap.Threads
	}
	live, deleted := signal(threads(reply("false"))), signal(threads(reply("true")))
	if live == deleted {
		t.Errorf("deleting a reply left the signal at %s", live)
	}
	added := signal(threads(reply("true") + `,{"id":3,"content":"z","author":{"id":"v"}}`))
	if added == deleted {
		t.Errorf("a reply added beside a deleted one left the signal at %s", added)
	}
}

// TestWaitAzureReviewSignalMoves: a vote, a reply, and a resolution each move
// the signal.
func TestWaitAzureReviewSignalMoves(t *testing.T) {
	t.Parallel()
	base, err := readAzureWait(waReviewBase(), untilReviewChanged)
	if err != nil {
		t.Fatal(err)
	}
	for name, host := range map[string]*azureWaitHost{
		"vote": waReviewBase().set(waReviewersRoute, core.Result{Stdout: `{"value":[{"id":"r2","vote":10},{"id":"r1","vote":10}]}`}),
		"reply": waReviewBase().set(waThreadsRoute, waList(waThread("2", "fixed", waComment),
			waThread("1", "active", waComment+`,{"id":2,"content":"y","author":{"id":"v"}}`))),
		"resolution": waReviewBase().set(waThreadsRoute, waList(waThread("2", "fixed", waComment), waThread("1", "fixed", waComment))),
	} {
		moved, err := readAzureWait(host, untilReviewChanged)
		if err != nil || moved.Reviews+moved.Threads == base.Reviews+base.Threads {
			t.Errorf("%s did not move the signal: %+v, %v", name, moved, err)
		}
	}
}

func TestWaitAzureReviewReadsRefuse(t *testing.T) {
	t.Parallel()
	for name, host := range map[string]*azureWaitHost{
		"reviewers failed":    waReviewBase().set(waReviewersRoute, core.Result{Stderr: "boom", ExitCode: 1}),
		"reviewers no list":   waReviewBase().set(waReviewersRoute, core.Result{Stdout: `{}`}),
		"threads failed":      waReviewBase().set(waThreadsRoute, core.Result{Stderr: "boom", ExitCode: 1}),
		"threads no list":     waReviewBase().set(waThreadsRoute, core.Result{Stdout: `{}`}),
		"threads count short": waReviewBase().set(waThreadsRoute, core.Result{Stdout: `{"count":3,"value":[]}`}),
		"unreadable status":   waReviewBase().set(waThreadsRoute, waList(waThread("1", "weird", waComment))),
	} {
		if snap, err := readAzureWait(host, untilReviewChanged); err == nil {
			t.Errorf("%s observed %+v", name, snap)
		}
	}
}

func TestWaitAzureReadsReviewsOnlyWhenWaitedOn(t *testing.T) {
	t.Parallel()
	host := waReviewBase()
	if _, err := readAzureWait(host, untilMerged); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{waReviewersRoute, waThreadsRoute} {
		if strings.Contains(strings.Join(host.calls, "\n"), route) {
			t.Errorf("read %q for a wait that is not on reviews", route)
		}
	}
}

func TestWaitAzureRefusesABadTargetBeforeAnyRead(t *testing.T) {
	t.Parallel()
	for name, env := range map[string]map[string]string{
		"no org": {}, "off the allowlist": {"AZURE_DEVOPS_ORG": "https://evil.example.com/acme"},
	} {
		host := waHost()
		req := &core.ReadRequest{Repo: "acme/app", Pr: "7", Runtime: &core.Runtime{Commander: host, Env: env}}
		if _, err := (&WaitProbe{}).Read(context.Background(), req, "azure", untilMerged); err == nil || len(host.calls) != 0 {
			t.Errorf("%s: err %v after %d call(s)", name, err, len(host.calls))
		}
	}
}
