package readycore

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

const (
	wbHead  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	wbShort = "bbbbbbbbbbbb"
	wbAPI   = "https://api.bitbucket.org/2.0/repositories/acme/app"
	wbPull  = wbAPI + "/pullrequests/7"
)

// bitbucketWaitHost answers exact argv lines; any other argv fails and is
// recorded, so a stray call is visible.
type bitbucketWaitHost struct {
	routes map[string]core.Result
	// once names routes that answer a single time; a repeat is a failed read.
	once  map[string]bool
	calls []string
}

func (*bitbucketWaitHost) LookPath(string) error { return nil }

func (h *bitbucketWaitHost) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	line := strings.Join(cmd.Argv, " ")
	repeat := h.once[line] && slices.Contains(h.calls, line)
	h.calls = append(h.calls, line)
	if repeat {
		return core.Result{Stderr: "HTTP 404", ExitCode: 1}, nil
	}
	if res, ok := h.routes[line]; ok {
		return res, nil
	}
	return core.Result{Stderr: "unrouted", ExitCode: 1}, nil
}

func wbPullDoc(state, head, participants string) string {
	return `{"state":"` + state + `","draft":false,"source":{"commit":{"hash":"` + head + `"}},"participants":` + participants + `}`
}

func wbStatus(key, state, commit string) string {
	return `{"key":"` + key + `","state":"` + state + `","links":{"commit":{"href":"` + wbAPI + `/commit/` + commit + `"}}}`
}

func wbRows(rows ...string) core.Result {
	return core.Result{Stdout: `{"values":[` + strings.Join(rows, ",") + `]}`}
}

func wbHost() *bitbucketWaitHost {
	return &bitbucketWaitHost{routes: map[string]core.Result{
		"curl --config - -sf " + wbPull:                            {Stdout: wbPullDoc("OPEN", wbHead, `[]`)},
		"curl --config - -sfL " + wbPull + "/statuses?pagelen=100": wbRows(),
		"curl --config - -sfL " + wbPull + "/comments?pagelen=100": wbRows(),
	}}
}

func readBitbucketWait(host *bitbucketWaitHost, until string) (*WaitSnapshot, error) {
	req := &core.ReadRequest{
		Repo: "acme/app", Pr: "7",
		Runtime: &core.Runtime{Commander: host, Env: map[string]string{"BITBUCKET_TOKEN": "tok"}},
	}
	return (&WaitProbe{}).Read(context.Background(), req, "bitbucket", until)
}

func (h *bitbucketWaitHost) set(route string, res core.Result) *bitbucketWaitHost {
	h.routes[route] = res
	return h
}

const (
	wbPullRoute     = "curl --config - -sf " + wbPull
	wbStatusesRoute = "curl --config - -sfL " + wbPull + "/statuses?pagelen=100"
	wbCommentsRoute = "curl --config - -sfL " + wbPull + "/comments?pagelen=100"
)

func TestWaitBitbucketStates(t *testing.T) {
	t.Parallel()
	for state, want := range map[string]string{"OPEN": "OPEN", "MERGED": "MERGED", "DECLINED": "CLOSED", "SUPERSEDED": "CLOSED"} {
		host := wbHost().set(wbPullRoute, core.Result{Stdout: wbPullDoc(state, wbHead, `[]`)})
		snap, err := readBitbucketWait(host, untilMerged)
		if err != nil || snap.State != want || snap.Head != wbHead {
			t.Errorf("%s: %+v, %v", state, snap, err)
		}
	}
}

func TestWaitBitbucketChecks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                string
		rows                []string
		known, done, passed bool
	}{
		{name: "none", rows: nil},
		{name: "running", rows: []string{wbStatus("a", "INPROGRESS", wbHead)}, known: true},
		{name: "green", rows: []string{wbStatus("a", "SUCCESSFUL", wbHead)}, known: true, done: true, passed: true},
		{name: "failed", rows: []string{wbStatus("a", "FAILED", wbHead), wbStatus("b", "SUCCESSFUL", wbHead)}, known: true, done: true},
		{name: "stopped", rows: []string{wbStatus("a", "STOPPED", wbHead)}, known: true, done: true},
		{name: "an older commit's green", rows: []string{wbStatus("a", "SUCCESSFUL", strings.Repeat("c", 40))}},
		{
			name: "one running among green", rows: []string{wbStatus("a", "SUCCESSFUL", wbHead), wbStatus("b", "INPROGRESS", wbHead)},
			known: true,
		},
	} {
		host := wbHost().set(wbStatusesRoute, wbRows(tc.rows...))
		snap, err := readBitbucketWait(host, untilChecksGreen)
		if err != nil || snap.ChecksKnown != tc.known || snap.ChecksDone != tc.done || snap.ChecksGreen != (tc.passed && tc.done) {
			t.Errorf("%s: %+v, %v", tc.name, snap, err)
		}
	}
}

// TestWaitBitbucketUnreadChecks: a statuses read that failed is never green or
// done, and refuses where the wait is on it.
func TestWaitBitbucketUnreadChecks(t *testing.T) {
	t.Parallel()
	for _, answer := range []core.Result{
		{Stderr: "HTTP 502", ExitCode: 1},
		{Stdout: `{}`},
		{Stdout: `{"values":[{"state":"SUCCESSFUL"}]}`},
		{Stdout: `{"values":[],"next":7}`},
		{Stdout: ``},
		// A state the host does not define is no reading, so a new one can
		// never read as finished or as a pass.
		wbRows(wbStatus("a", "PAUSED", wbHead)),
		wbRows(`{"key":"a","links":{"commit":{"href":"` + wbAPI + `/commit/` + wbHead + `"}}}`),
		wbRows(`{"key":"a","state":null,"links":{"commit":{"href":"` + wbAPI + `/commit/` + wbHead + `"}}}`),
	} {
		checkUnreadChecks(t, answer)
	}
}

// checkUnreadChecks holds one unreadable statuses answer to both outcomes: a
// refusal where the wait is on the checks, unknown checks everywhere else.
func checkUnreadChecks(t *testing.T, answer core.Result) {
	t.Helper()
	for _, until := range []string{untilChecksGreen, untilChecksDone} {
		host := wbHost().set(wbStatusesRoute, answer)
		if snap, err := readBitbucketWait(host, until); err == nil {
			t.Errorf("%+v under %s observed %+v", answer, until, snap)
		}
	}
	host := wbHost().set(wbStatusesRoute, answer)
	snap, err := readBitbucketWait(host, untilMerged)
	if err != nil || snap.ChecksKnown || snap.ChecksGreen || snap.ChecksDone {
		t.Errorf("%+v under merged: %+v, %v", answer, snap, err)
	}
}

// TestWaitBitbucketStatusNamesTheHeadsAbbreviation: a status that writes the
// head's abbreviation is bound by resolving it, so one that does not resolve
// can never read as the head's green.
func TestWaitBitbucketStatusNamesTheHeadsAbbreviation(t *testing.T) {
	t.Parallel()
	commit := "curl --config - -sf " + wbAPI + "/commit/" + wbShort
	host := wbHost().
		set(wbPullRoute, core.Result{Stdout: wbPullDoc("OPEN", wbShort, `[]`)}).
		set(wbStatusesRoute, wbRows(wbStatus("a", "SUCCESSFUL", wbShort))).
		set(commit, core.Result{Stdout: `{"hash":"` + wbHead + `"}`})
	host.once = map[string]bool{commit: true}
	if snap, err := readBitbucketWait(host, untilChecksGreen); err == nil {
		t.Errorf("an unresolvable status read as %+v", snap)
	}
}

// TestWaitBitbucketHead: a head that is not named in full is a read to retry.
func TestWaitBitbucketHead(t *testing.T) {
	t.Parallel()
	host := wbHost().set(wbPullRoute, core.Result{Stdout: wbPullDoc("OPEN", wbShort, `[]`)})
	host.routes["curl --config - -sf "+wbAPI+"/commit/"+wbShort] = core.Result{Stdout: `{"hash":"` + wbHead + `"}`}
	if snap, err := readBitbucketWait(host, untilMerged); err != nil || snap.Head != wbHead {
		t.Fatalf("a resolvable head: %+v, %v", snap, err)
	}
	host = wbHost().set(wbPullRoute, core.Result{Stdout: wbPullDoc("OPEN", wbShort, `[]`)})
	_, err := readBitbucketWait(host, untilMerged)
	if _, ok := errors.AsType[*waitIncompleteError](err); !ok {
		t.Fatalf("an unresolvable head read as %v", err)
	}
	if strings.Contains(strings.Join(host.calls, "\n"), "/statuses") {
		t.Errorf("statuses were read for an unnamed head: %q", host.calls)
	}
}

func TestWaitBitbucketRefusesAShapelessPull(t *testing.T) {
	t.Parallel()
	for _, answer := range []string{``, `{}`, `[]`, `{"state":"OPEN"}`, `{"state":"WEIRD","draft":false}`} {
		host := wbHost().set(wbPullRoute, core.Result{Stdout: answer})
		if snap, err := readBitbucketWait(host, untilMerged); err == nil {
			t.Errorf("%q observed %+v", answer, snap)
		}
	}
}

const wbInline = `"inline":{"path":"a.go","to":1}`

func wbComment(id int, extra string) string {
	return `{"id":` + string(rune('0'+id)) + `,"content":{"raw":"x"},` + wbInline + `,"user":{"uuid":"{u}"}` + extra + `}`
}

const wbParticipants = `[{"user":{"uuid":"{b}"},"approved":false,"state":null},` +
	`{"user":{"uuid":"{a}"},"approved":true,"state":"approved"}]`

// wbReviewBase is a pull request with two participants and two threads, one of
// them resolved.
func wbReviewBase() *bitbucketWaitHost {
	return wbHost().
		set(wbPullRoute, core.Result{Stdout: wbPullDoc("OPEN", wbHead, wbParticipants)}).
		set(wbCommentsRoute, wbRows(wbComment(1, ``), wbComment(2, `,"resolution":{"type":"comment_resolution"}`)))
}

// wbReviewMutations are the changes a review wait must see.
func wbReviewMutations() map[string]func(*bitbucketWaitHost) {
	const resolved = `,"resolution":{"type":"comment_resolution"}`
	return map[string]func(*bitbucketWaitHost){
		"a reply": func(h *bitbucketWaitHost) {
			h.set(wbCommentsRoute, wbRows(wbComment(1, ``), wbComment(2, resolved), wbComment(3, `,"parent":{"id":1}`)))
		},
		"a resolution": func(h *bitbucketWaitHost) {
			h.set(wbCommentsRoute, wbRows(wbComment(1, resolved), wbComment(2, resolved)))
		},
		"an approval": func(h *bitbucketWaitHost) {
			h.set(wbPullRoute, core.Result{Stdout: wbPullDoc("OPEN", wbHead,
				`[{"user":{"uuid":"{b}"},"approved":true,"state":"approved"},{"user":{"uuid":"{a}"},"approved":true,"state":"approved"}]`)})
		},
		"a change request": func(h *bitbucketWaitHost) {
			h.set(wbPullRoute, core.Result{Stdout: wbPullDoc("OPEN", wbHead,
				`[{"user":{"uuid":"{b}"},"approved":false,"state":"changes_requested"},{"user":{"uuid":"{a}"},"approved":true,"state":"approved"}]`)})
		},
	}
}

func TestWaitBitbucketReviewSignal(t *testing.T) {
	t.Parallel()
	first, err := readBitbucketWait(wbReviewBase(), untilReviewChanged)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first.Reviews, `"user":"{a}"`) || strings.Index(first.Reviews, "{a}") > strings.Index(first.Reviews, "{b}") {
		t.Errorf("reviews = %s, want participants sorted by account", first.Reviews)
	}
	for name, mutate := range wbReviewMutations() {
		host := wbReviewBase()
		mutate(host)
		checkReviewMoved(t, name, host, first)
	}
	reordered := wbReviewBase().set(wbPullRoute, core.Result{Stdout: wbPullDoc("OPEN", wbHead,
		`[{"user":{"uuid":"{a}"},"approved":true,"state":"approved"},{"user":{"uuid":"{b}"},"approved":false,"state":null}]`)})
	if next, err := readBitbucketWait(reordered, untilReviewChanged); err != nil || next.Reviews != first.Reviews {
		t.Errorf("a reorder read as a change: %v", err)
	}
}

// checkReviewMoved holds one change to the rule that it moves the signal.
func checkReviewMoved(t *testing.T, name string, host *bitbucketWaitHost, first *WaitSnapshot) {
	t.Helper()
	next, err := readBitbucketWait(host, untilReviewChanged)
	if err != nil || (next.Reviews == first.Reviews && next.Threads == first.Threads) {
		t.Errorf("%s did not move the review signal: %v", name, err)
	}
}

// TestWaitBitbucketUnreadReviewSignal: a review signal that cannot be read in
// full is no signal, so it can never read as unchanged.
func TestWaitBitbucketUnreadReviewSignal(t *testing.T) {
	t.Parallel()
	for name, host := range map[string]*bitbucketWaitHost{
		"no participants": wbHost().set(wbPullRoute, core.Result{Stdout: `{"state":"OPEN","draft":false,` +
			`"source":{"commit":{"hash":"` + wbHead + `"}}}`}),
		"a participant without an account": wbHost().set(wbPullRoute, core.Result{Stdout: wbPullDoc("OPEN", wbHead,
			`[{"approved":true,"state":null}]`)}),
		"a participant without a flag": wbHost().set(wbPullRoute, core.Result{Stdout: wbPullDoc("OPEN", wbHead,
			`[{"user":{"uuid":"{a}"},"state":null}]`)}),
		"a participant state of a kind": wbHost().set(wbPullRoute, core.Result{Stdout: wbPullDoc("OPEN", wbHead,
			`[{"user":{"uuid":"{a}"},"approved":true,"state":7}]`)}),
		"a failed comment page":          wbHost().set(wbCommentsRoute, core.Result{Stderr: "HTTP 502", ExitCode: 1}),
		"an unreadable next":             wbHost().set(wbCommentsRoute, core.Result{Stdout: `{"values":[],"next":7}`}),
		"a comment that is no row":       wbHost().set(wbCommentsRoute, core.Result{Stdout: `{"values":[null]}`}),
		"a resolution that is no object": wbHost().set(wbCommentsRoute, wbRows(wbComment(1, `,"resolution":7`))),
		"an empty resolution":            wbHost().set(wbCommentsRoute, wbRows(wbComment(1, `,"resolution":{}`))),
		"a resolution with no type":      wbHost().set(wbCommentsRoute, wbRows(wbComment(1, `,"resolution":{"user":{}}`))),
	} {
		if snap, err := readBitbucketWait(host, untilReviewChanged); err == nil {
			t.Errorf("%s observed %+v", name, snap)
		}
	}
}
