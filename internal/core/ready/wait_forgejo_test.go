package readycore

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

const (
	wfHead = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	wfAPI  = "https://forgejo.invalid/api/v1/repos/acme/app"
	wfPull = wfAPI + "/pulls/7"
	wfRead = "curl --config - -sf "

	wfPullRoute     = wfRead + wfPull
	wfStatusRoute   = wfRead + "-i " + wfAPI + "/commits/" + wfHead + "/status?limit=50&page=1"
	wfReviewsRoute  = wfRead + "-i " + wfPull + "/reviews?limit=50&page=1"
	wfCommentsRoute = wfRead + wfPull + "/reviews/301/comments"
	wfTunnel        = "HTTP/1.1 200 Connection established\r\n\r\n"
)

// forgejoWaitHost answers exact argv lines; any other argv fails and is
// recorded, so a stray call is visible.
type forgejoWaitHost struct {
	routes map[string]core.Result
	calls  []string
}

func (*forgejoWaitHost) LookPath(string) error { return nil }

func (h *forgejoWaitHost) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	line := strings.Join(cmd.Argv, " ")
	h.calls = append(h.calls, line)
	if res, ok := h.routes[line]; ok {
		return res, nil
	}
	return core.Result{Stderr: "unrouted", ExitCode: 1}, nil
}

func (h *forgejoWaitHost) set(route string, res core.Result) *forgejoWaitHost {
	h.routes[route] = res
	return h
}

func wfPullDoc(state string, merged bool) string {
	return `{"state":"` + state + `","merged":` + strconv.FormatBool(merged) + `,"draft":false,"mergeable":true,"head":{"sha":"` + wfHead + `"}}`
}

func wfStatuses(rows ...string) core.Result {
	if len(rows) == 0 {
		return core.Result{Stdout: "HTTP/2 200 \r\n\r\n{}"}
	}
	return core.Result{Stdout: "HTTP/2 200 \r\nX-Total-Count: " + strconv.Itoa(len(rows)) + "\r\n\r\n{\"statuses\":[" + strings.Join(rows, ",") + "]}"}
}

func wfStatus(name, state string) string {
	return `{"context":"` + name + `","status":"` + state + `"}`
}

func wfList(total int, rows string) core.Result {
	return core.Result{Stdout: "HTTP/2 200 \r\nX-Total-Count: " + strconv.Itoa(total) + "\r\n\r\n" + rows}
}

func wfHost() *forgejoWaitHost {
	return &forgejoWaitHost{routes: map[string]core.Result{
		wfPullRoute:    {Stdout: wfPullDoc("open", false)},
		wfStatusRoute:  wfStatuses(),
		wfReviewsRoute: wfList(0, `[]`),
	}}
}

func readForgejoWait(host *forgejoWaitHost, until string) (*WaitSnapshot, error) {
	req := &core.ReadRequest{
		Repo: "acme/app", Pr: "7",
		Runtime: &core.Runtime{Commander: host, Env: map[string]string{"FORGEJO_HOST": "https://forgejo.invalid", "FORGEJO_TOKEN": "tok"}},
	}
	return (&WaitProbe{}).Read(context.Background(), req, "forgejo", until)
}

func TestWaitForgejoStates(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		pull, want string
	}{
		"open":   {wfPullDoc("open", false), "OPEN"},
		"merged": {wfPullDoc("closed", true), "MERGED"},
		"closed": {wfPullDoc("closed", false), "CLOSED"},
	} {
		host := wfHost().set(wfPullRoute, core.Result{Stdout: tc.pull})
		snap, err := readForgejoWait(host, untilMerged)
		if err != nil || snap.State != tc.want || snap.Head != wfHead {
			t.Errorf("%s: %+v, %v", name, snap, err)
		}
	}
}

func TestWaitForgejoChecks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                string
		rows                []string
		known, done, passed bool
	}{
		{name: "none"},
		{name: "running", rows: []string{wfStatus("a", "pending")}, known: true},
		{name: "green", rows: []string{wfStatus("a", "success")}, known: true, done: true, passed: true},
		{name: "skipped", rows: []string{wfStatus("a", "skipped")}, known: true, done: true, passed: true},
		{name: "failed", rows: []string{wfStatus("a", "failure"), wfStatus("b", "success")}, known: true, done: true},
		{name: "errored", rows: []string{wfStatus("a", "error")}, known: true, done: true},
		{name: "warning is failing", rows: []string{wfStatus("a", "warning")}, known: true, done: true},
		{name: "one running among green", rows: []string{wfStatus("a", "success"), wfStatus("b", "pending")}, known: true},
	} {
		host := wfHost().set(wfStatusRoute, wfStatuses(tc.rows...))
		snap, err := readForgejoWait(host, untilChecksGreen)
		if err != nil || snap.ChecksKnown != tc.known || snap.ChecksDone != tc.done || snap.ChecksGreen != (tc.passed && tc.done) {
			t.Errorf("%s: %+v, %v", tc.name, snap, err)
		}
	}
}

// wfExpectNotFinished fails when an unreadable status answer ever reads as
// checks that finished or passed.
func wfExpectNotFinished(t *testing.T, answer core.Result, until string) {
	t.Helper()
	snap, err := readForgejoWait(wfHost().set(wfStatusRoute, answer), until)
	if err != nil {
		return
	}
	if snap.ChecksKnown && snap.ChecksGreen || until == untilChecksGreen && (snap.ChecksGreen || snap.ChecksDone) {
		t.Errorf("%+v under %s read as finished: %+v", answer, until, snap)
	}
}

// TestWaitForgejoUnreadChecks: a statuses read that failed is never green or
// done, and refuses where the wait is on it.
func TestWaitForgejoUnreadChecks(t *testing.T) {
	t.Parallel()
	for _, answer := range []core.Result{
		{Stderr: "HTTP 502", ExitCode: 1},
		{Stdout: ``},
		{Stdout: "HTTP/2 200 \r\n\r\n[]"},
		{Stdout: "HTTP/2 200 \r\n\r\n{\"statuses\":[" + wfStatus("a", "success") + "]}"},
		{Stdout: wfTunnel + "HTTP/2 403 \r\n\r\n{\"message\":\"no\"}"},
		wfStatuses(wfStatus("a", "paused")),
		wfStatuses(`{"status":"success"}`),
	} {
		for _, until := range []string{untilChecksGreen, untilChecksDone} {
			wfExpectNotFinished(t, answer, until)
		}
		snap, err := readForgejoWait(wfHost().set(wfStatusRoute, answer), untilMerged)
		if err != nil || snap.ChecksKnown || snap.ChecksGreen || snap.ChecksDone {
			t.Errorf("%+v under merged: %+v, %v", answer, snap, err)
		}
	}
}

// TestWaitForgejoUnreadChecksDone: the same unreadable lists refuse a wait on
// the checks being done, with no other reading to fall back on.
func TestWaitForgejoUnreadChecksDone(t *testing.T) {
	t.Parallel()
	for _, answer := range []core.Result{{Stderr: "HTTP 502", ExitCode: 1}, {Stdout: wfTunnel + "HTTP/2 403 \r\n\r\n{}"}} {
		if snap, err := readForgejoWait(wfHost().set(wfStatusRoute, answer), untilChecksDone); err == nil {
			t.Errorf("an unreadable status list under checks-done observed %+v", snap)
		}
	}
}

func TestWaitForgejoRefusesAShapelessPull(t *testing.T) {
	t.Parallel()
	for _, answer := range []string{``, `{}`, `[]`, `{"state":"open"}`, `{"state":"weird","merged":false,"draft":false,"head":{"sha":"` + wfHead + `"}}`} {
		if snap, err := readForgejoWait(wfHost().set(wfPullRoute, core.Result{Stdout: answer}), untilMerged); err == nil {
			t.Errorf("%q observed %+v", answer, snap)
		}
	}
}

func wfComment(id int, resolver string) string {
	return `{"id":` + strconv.Itoa(id) + `,"pull_request_review_id":301,"path":"a.go","position":` + strconv.Itoa(id) +
		`,"user":{"login":"rev"},"created_at":"2026-01-01T00:00:00Z","resolver":` + resolver + `}`
}

func wfReviewRow(id int, state, at string) string {
	return `{"id":` + strconv.Itoa(id) + `,"state":"` + state + `","submitted_at":"` + at + `","stale":false,"dismissed":false}`
}

const wfReviewRows = `[{"id":302,"state":"APPROVED","submitted_at":"2026-01-02T00:00:00Z","stale":false,"dismissed":false},` +
	`{"id":301,"state":"COMMENT","submitted_at":"2026-01-01T00:00:00Z","stale":false,"dismissed":false}]`

// wfReviewBase is a pull request with two submitted reviews and two threads,
// one of them resolved.
func wfReviewBase() *forgejoWaitHost {
	return wfHost().
		set(wfReviewsRoute, wfList(2, wfReviewRows)).
		set(wfCommentsRoute, core.Result{Stdout: `[` + wfComment(1, `null`) + `,` + wfComment(2, `{"login":"mate"}`) + `]`}).
		set(wfRead+wfPull+"/reviews/302/comments", core.Result{Stdout: `[]`})
}

func wfMutations() map[string]func(*forgejoWaitHost) {
	return map[string]func(*forgejoWaitHost){
		"a reply": func(h *forgejoWaitHost) {
			reply := `{"id":9,"pull_request_review_id":301,"path":"a.go","position":1,"user":{"login":"mate"},"created_at":"2026-01-03T00:00:00Z","resolver":null}`
			h.set(wfCommentsRoute, core.Result{Stdout: `[` + wfComment(1, `null`) + `,` + wfComment(2, `{"login":"mate"}`) + `,` + reply + `]`})
		},
		"a resolution": func(h *forgejoWaitHost) {
			h.set(wfCommentsRoute, core.Result{Stdout: `[` + wfComment(1, `{"login":"mate"}`) + `,` + wfComment(2, `{"login":"mate"}`) + `]`})
		},
		"a dismissal": func(h *forgejoWaitHost) {
			h.set(wfReviewsRoute, wfList(2, strings.Replace(wfReviewRows, `"dismissed":false}`, `"dismissed":true}`, 1)))
		},
		"a stale review": func(h *forgejoWaitHost) {
			h.set(wfReviewsRoute, wfList(2, strings.Replace(wfReviewRows, `"stale":false`, `"stale":true`, 1)))
		},
		"a changed verdict": func(h *forgejoWaitHost) {
			h.set(wfReviewsRoute, wfList(2, strings.Replace(wfReviewRows, "APPROVED", "REQUEST_CHANGES", 1)))
		},
		"a new review": func(h *forgejoWaitHost) {
			h.set(wfReviewsRoute, wfList(3, `[{"id":303,"state":"COMMENT","submitted_at":"2026-01-04T00:00:00Z","stale":false,"dismissed":false},`+wfReviewRows[1:]))
			h.set(wfRead+wfPull+"/reviews/303/comments", core.Result{Stdout: `[]`})
		},
	}
}

// TestWaitForgejoReviewSignalMoves pins what a review wait must see, and that
// the host's order is not part of the signal.
func TestWaitForgejoReviewSignalMoves(t *testing.T) {
	t.Parallel()
	base, err := readForgejoWait(wfReviewBase(), untilReviewChanged)
	if err != nil {
		t.Fatal(err)
	}
	again, err := readForgejoWait(wfReviewBase(), untilReviewChanged)
	if err != nil {
		t.Fatal(err)
	}
	if again.Reviews != base.Reviews || again.Threads != base.Threads {
		t.Errorf("an unchanged pull request moved the signal: %+v vs %+v", base, again)
	}
	reordered := wfReviewBase()
	reordered.set(wfReviewsRoute, wfList(2, `[`+wfReviewRow(301, "COMMENT", "2026-01-01T00:00:00Z")+`,`+
		wfReviewRow(302, "APPROVED", "2026-01-02T00:00:00Z")+`]`))
	if snap, err := readForgejoWait(reordered, untilReviewChanged); err != nil || snap.Reviews != base.Reviews {
		t.Errorf("the host's order moved the signal: %+v, %v", snap, err)
	}
	for name, mutate := range wfMutations() {
		wfExpectMoved(t, base, name, mutate)
	}
}

// wfExpectMoved fails when a change to the pull request leaves the review
// signal exactly as it was.
func wfExpectMoved(t *testing.T, base *WaitSnapshot, name string, mutate func(*forgejoWaitHost)) {
	t.Helper()
	host := wfReviewBase()
	mutate(host)
	snap, err := readForgejoWait(host, untilReviewChanged)
	if err != nil || snap.Reviews == base.Reviews && snap.Threads == base.Threads {
		t.Errorf("%s did not move the signal: %+v, %v", name, snap, err)
	}
}

// TestWaitForgejoReviewReadFailsClosed: a review list, comment list, or draft
// that cannot be read to its end is a refusal, never an unchanged signal.
func TestWaitForgejoReviewReadFailsClosed(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*forgejoWaitHost){
		"no total":    func(h *forgejoWaitHost) { h.set(wfReviewsRoute, core.Result{Stdout: "HTTP/2 200 \r\n\r\n[]"}) },
		"failed list": func(h *forgejoWaitHost) { h.set(wfReviewsRoute, core.Result{Stderr: "boom", ExitCode: 1}) },
		"proxied 403": func(h *forgejoWaitHost) {
			h.set(wfReviewsRoute, core.Result{Stdout: wfTunnel + "HTTP/2 403 \r\nX-Total-Count: 0\r\n\r\n[]"})
		},
		"bad comments": func(h *forgejoWaitHost) { h.set(wfCommentsRoute, core.Result{Stdout: `{}`}) },
		"missing page": func(h *forgejoWaitHost) { h.set(wfCommentsRoute, core.Result{Stderr: "boom", ExitCode: 1}) },
	} {
		host := wfReviewBase()
		set(host)
		if snap, err := readForgejoWait(host, untilReviewChanged); err == nil {
			t.Errorf("%s observed %+v", name, snap)
		}
	}
}

func TestWaitForgejoReadsReviewsOnlyWhenWaitingOnThem(t *testing.T) {
	t.Parallel()
	host := wfReviewBase()
	if _, err := readForgejoWait(host, untilMerged); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(host.calls, "\n"), "/reviews") {
		t.Errorf("a merged wait read the reviews: %q", host.calls)
	}
}
