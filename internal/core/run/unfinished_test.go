package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// earlyReview is what an agent writes before it has found anything: a whole
// and valid review without a finding.
const earlyReview = `{"schema_version":"1","summary":"No new issues found.","findings":[],` + fixtureReceipts + `}`

func recorded(t *testing.T, req *core.RunRequest) *core.RefusalError {
	t.Helper()
	_, ref := recordcore.Run(t.Context(), &recordcore.Request{ReadRequest: req.ReadRequest, Effective: core.Defaults()})
	return ref
}

// gated is what gate says of the evidence, once some review was recorded.
func gated(t *testing.T, req *core.RunRequest, dir string) (evidence string, passed bool) {
	t.Helper()
	writeUnder(t, dir, "findings.json", "[]")
	resp, ref := reportcore.Run(t.Context(), &reportcore.Request{
		ReadRequest: req.ReadRequest, Flags: reportcore.Flags{Check: "important", Live: "skip"},
	})
	if ref != nil {
		t.Fatalf("gate refuses, want it to judge: %v", ref)
	}
	return gateDetail(resp.Gate, "evidence"), resp.Gate.Passed
}

// oneReviewer runs a single reviewer that leaves review and then ends as res
// and err say.
func oneReviewer(t *testing.T, review string, res core.Result, err error) (*core.RunRequest, *scripted, string) {
	t.Helper()
	req, inner := resumeFixture(t, "local-unfinished")
	req.FindersRaw, req.RoundsRaw = "1", "1"
	cmdr := &scripted{res: res, err: err}
	if review != "" {
		cmdr.write = func() { writeUnder(t, inner.dir, reviewFile, review) }
	}
	req.Commander = cmdr
	return req, cmdr, inner.dir
}

const brokeOff = `{"type":"result","subtype":"error_during_execution","is_error":true,"total_cost_usd":0.4}`

func TestAnUnfinishedReviewerLeavesNoReview(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		code string
		says string
		res  core.Result
	}{
		"it failed":            {res: core.Result{ExitCode: 1}, code: codeAgentFailed, says: "claude exited 1"},
		"it ran out of time":   {res: core.Result{ExitCode: -1, TimedOut: true}, code: codeAgentTimeout, says: "watchdog"},
		"it broke off, exit 0": {res: core.Result{Stdout: brokeOff}, code: codeAgentFailed, says: "exited 0, but reports that it broke off (error_during_execution)"},
		"it left processes":    {res: core.Result{Unended: true}, code: codeAgentFailed, says: "left processes running"},
		"its end is not known": {err: errors.New("wait: lost"), code: codeAgentSpawnFailed, says: "wait: lost"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req, _, dir := oneReviewer(t, earlyReview, tc.res, tc.err)
			req.SpendReceipt = true // as the command line always asks for
			if _, ref := Run(t.Context(), req); ref == nil || ref.Code != tc.code {
				t.Fatalf("run = %v, want %s", ref, tc.code)
			}
			assertNoReview(t, req, dir, tc.says)
		})
	}
}

func assertNoReview(t *testing.T, req *core.RunRequest, dir, says string) {
	t.Helper()
	if ref := recorded(t, req); ref == nil || ref.Code != readcommon.CodeReviewUnfinished || !strings.Contains(ref.Message, says) {
		t.Errorf("record = %v, want review-unfinished that says %q", ref, says)
	}
	if evidence, passed := gated(t, req, dir); passed || !strings.Contains(evidence, says) || !strings.Contains(evidence, "[review-unfinished]") {
		t.Errorf("gate passed: %v, evidence %q, want a no that says %q", passed, evidence, says)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, reviewFile)); err != nil || len(raw) == 0 {
		t.Errorf("the unfinished file is gone: %v", err)
	}
}

// A process that is killed writes nothing more, so what counts is what the
// bundle says while the agent is at work.
func TestAReviewIsUnfinishedWhileTheAgentWorks(t *testing.T) {
	t.Parallel()
	checkWhileTheAgentWorks(t)
}

func TestTheSameBehindALinkedFolder(t *testing.T) {
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Skipf("no links here: %v", err)
	}
	t.Setenv("TMPDIR", link)
	t.Setenv("GOTMPDIR", link)
	// A test keeps the temporary folder it asked for first, a subtest gets its own.
	t.Run("at work", checkWhileTheAgentWorks)
}

func checkWhileTheAgentWorks(t *testing.T) {
	t.Helper()
	req, cmdr, dir := oneReviewer(t, earlyReview, core.Result{}, nil)
	write := cmdr.write
	cmdr.write = func() {
		write()
		assertNoReview(t, req, dir, "claude began at ")
		resp, ref := recordcore.Run(t.Context(), &recordcore.Request{ReadRequest: req.ReadRequest, Effective: core.Defaults(), DryRun: true})
		if ref != nil || !strings.Contains(strings.Join(resp.Warnings, "\n"), "the review is not finished") {
			t.Errorf("the agent's own check = %v, want it to work and to warn", ref)
		}
	}
	if _, ref := Run(t.Context(), req); ref != nil || cmdr.calls != 1 {
		t.Fatalf("run = %v after %d launches", ref, cmdr.calls)
	}
	if ref := recorded(t, req); ref != nil {
		t.Errorf("record after a clean end = %v", ref)
	}
	if evidence, passed := gated(t, req, dir); !passed {
		t.Errorf("gate after a clean end says no, evidence %q", evidence)
	}
}

func TestACanceledReviewerLeavesNoReview(t *testing.T) {
	t.Parallel()
	req, cmdr, dir := oneReviewer(t, earlyReview, core.Result{ExitCode: -1}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	write := cmdr.write
	cmdr.write = func() { write(); cancel() }
	if _, ref := Run(ctx, req); ref == nil || ref.Code != codeCanceled {
		t.Fatalf("run = %v, want canceled", ref)
	}
	assertNoReview(t, req, dir, msgCanceled)
}

func TestTheNextCleanRunCounts(t *testing.T) {
	t.Parallel()
	req, cmdr, _ := oneReviewer(t, earlyReview, core.Result{ExitCode: 1}, nil)
	if _, ref := Run(t.Context(), req); ref == nil {
		t.Fatal("the first run passed")
	}
	cmdr.res = core.Result{}
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("the second run = %v", ref)
	}
	if ref := recorded(t, req); ref != nil {
		t.Errorf("record after the second run = %v", ref)
	}
}

// Two reviewers replace what a single one left, and their execution says from
// then on whether the review counts.
func TestTwoFindersReplaceAnUnfinishedReview(t *testing.T) {
	t.Parallel()
	req, inner := resumeFixture(t, "local-unfinished")
	req.FindersRaw, req.RoundsRaw, req.Commander = "1", "1", &scripted{
		write: func() { writeUnder(t, inner.dir, reviewFile, earlyReview) }, res: core.Result{ExitCode: 1},
	}
	if _, ref := Run(t.Context(), req); ref == nil {
		t.Fatal("the first run passed")
	}
	req.FindersRaw, req.RoundsRaw, req.Commander = "2", "", inner
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("two finders = %v", ref)
	}
	if ref := recorded(t, req); ref != nil {
		t.Errorf("record = %v", ref)
	}
}

// The first round's file is a review with something to repair. The second
// round was to repair it and did not end.
func TestAnUnfinishedRepairLeavesNoReview(t *testing.T) {
	t.Parallel()
	req, cmdr, dir := oneReviewer(t, "", core.Result{}, nil)
	req.RoundsRaw = "2"
	cmdr.write = func() {
		writeUnder(t, dir, reviewFile, strings.Replace(earlyReview, `"findings":[]`, `"findings":[{"path":"elsewhere.go","line":1}]`, 1))
		if cmdr.calls == 2 {
			writeUnder(t, dir, reviewFile, earlyReview)
			cmdr.res = core.Result{ExitCode: 1}
		}
	}
	if _, ref := Run(t.Context(), req); ref == nil || cmdr.calls != 2 {
		t.Fatalf("run = %v after %d launches, want a refusal after 2", ref, cmdr.calls)
	}
	assertNoReview(t, req, dir, "claude exited 1")
}

func TestARunThatNeverStartedTheAgentTakesNothingAway(t *testing.T) {
	t.Parallel()
	req, _, dir := oneReviewer(t, "", core.Result{}, &core.StartError{Err: errors.New("no such file")})
	writeUnder(t, dir, reviewFile, earlyReview)
	if _, ref := Run(t.Context(), req); ref == nil || ref.Code != codeAgentSpawnFailed {
		t.Fatalf("run = %v, want agent-spawn-failed", ref)
	}
	if ref := recorded(t, req); ref != nil {
		t.Errorf("record of the review that was there = %v", ref)
	}
}

func TestAnUnfinishedReviewStaysOneWhenTheNextAgentNeverStarts(t *testing.T) {
	t.Parallel()
	req, cmdr, dir := oneReviewer(t, earlyReview, core.Result{ExitCode: 1}, nil)
	if _, ref := Run(t.Context(), req); ref == nil {
		t.Fatal("the first run passed")
	}
	cmdr.write, cmdr.err = nil, &core.StartError{Err: errors.New("no such file")}
	if _, ref := Run(t.Context(), req); ref == nil {
		t.Fatal("the second run passed")
	}
	assertNoReview(t, req, dir, "claude exited 1")
}

func TestAMarkNobodyCanReadStillRefuses(t *testing.T) {
	t.Parallel()
	req, _, dir := oneReviewer(t, "", core.Result{}, nil)
	writeUnder(t, dir, reviewFile, earlyReview)
	if ref := recorded(t, req); ref != nil {
		t.Fatalf("record of a review written by hand = %v", ref)
	}
	writeUnder(t, dir, readcommon.UnfinishedFile, "{")
	assertNoReview(t, req, dir, "cannot be read")
}

func TestAReviewOfNothingIsFinished(t *testing.T) {
	t.Parallel()
	req, _, dir := oneReviewer(t, "", core.Result{}, nil)
	if err := readcommon.WriteUnfinished(dir, &readcommon.Unfinished{Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	if ref := (&state{req: req}).writeReviewOfNothing(dir, "Nothing was reviewed."); ref != nil {
		t.Fatal(ref)
	}
	if left := readcommon.ReviewUnfinished(dir); left != nil {
		t.Errorf("the review verdict wrote itself is unfinished: %+v", left)
	}
}

// Nothing shows that a review from before was finished. A run of 0.11.0 can
// have left it, and it can even be recorded.
func TestAnEarlierReviewDoesNotCountAfterAFailedRun(t *testing.T) {
	t.Parallel()
	req, _, dir := oneReviewer(t, "", core.Result{ExitCode: 1}, nil)
	writeUnder(t, dir, reviewFile, earlyReview)
	for _, before := range []string{"nobody recorded it", "it was recorded"} {
		if _, ref := Run(t.Context(), req); ref == nil {
			t.Fatalf("%s: the run passed", before)
		}
		assertNoReview(t, req, dir, "claude exited 1")
		if err := readcommon.ClearUnfinished(dir); err != nil {
			t.Fatal(err)
		}
		if ref := recorded(t, req); ref != nil {
			t.Fatalf("record without the mark: %v", ref)
		}
	}
}

func TestAnUntouchedUnfinishedReviewStaysUnfinished(t *testing.T) {
	t.Parallel()
	req, cmdr, dir := oneReviewer(t, earlyReview, core.Result{ExitCode: 1}, nil)
	for range 2 {
		if _, ref := Run(t.Context(), req); ref == nil {
			t.Fatal("the run passed")
		}
		assertNoReview(t, req, dir, "claude exited 1")
		cmdr.write = nil
	}
}

func TestTheHintForAReviewThatRunsSaysToWait(t *testing.T) {
	t.Parallel()
	for code, waits := range map[string]bool{"": true, codeAgentFailed: false} {
		ref := (&readcommon.Unfinished{Agent: "claude", Code: code, Reason: "claude exited 1"}).Refusal("", "")
		if hint := core.RefusalHint(ref); strings.HasPrefix(hint, "try: wait until") != waits || !strings.Contains(hint, "'verdict run'") {
			t.Errorf("code %q: hint %q, want one that says to wait: %v", code, hint, waits)
		}
	}
}

// The bundle can be fetched again while a single reviewer is at work. What it
// writes is then about a state that the bundle no longer holds.
func TestAReviewOfAnEarlierStateIsNone(t *testing.T) {
	t.Parallel()
	const says = "was fetched again while claude was at work"
	for name, change := range map[string]string{"another diff": "full.diff", "another head": "source.json"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req, cmdr, dir := oneReviewer(t, earlyReview, core.Result{}, nil)
			write := cmdr.write
			cmdr.write = func() { write(); fetchAgain(t, filepath.Join(dir, change)) }
			_, ref := Run(t.Context(), req)
			requireRef(t, ref, codeStaleArtifact, says)
			assertNoReview(t, req, dir, says)
		})
	}
}

func requireRef(t *testing.T, ref *core.RefusalError, code, says string) {
	t.Helper()
	if ref == nil || ref.Code != code || !strings.Contains(ref.Message, says) {
		t.Fatalf("refusal = %v, want %s that says %q", ref, code, says)
	}
}

// fetchAgain gives the file one letter of another state.
func fetchAgain(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	moved := strings.Replace(strings.Replace(string(raw), "new line 1", "new line I", 1), "aaaa", "aaab", 1)
	if err := os.WriteFile(path, []byte(moved), 0o600); err != nil || moved == string(raw) {
		t.Fatalf("%s did not change: %v", path, err)
	}
}

// rejecting is an agent that does not know --output-format, and whose binary is
// gone when it is started again without it.
type rejecting struct {
	*scripted
	starts int
}

func (r *rejecting) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if !slices.Contains(cmd.Argv, "-p") {
		return r.scripted.Run(ctx, cmd)
	}
	r.starts++
	if r.starts > 1 {
		return core.Result{}, &core.StartError{Err: errors.New("no such file")}
	}
	return core.Result{ExitCode: 1, Stdout: "error: unknown option '--output-format'\n"}, nil
}

func TestAFirstStartCountsWhenTheSecondFails(t *testing.T) {
	t.Parallel()
	req, inner, dir := oneReviewer(t, "", core.Result{}, nil)
	writeUnder(t, dir, reviewFile, earlyReview)
	cmdr := &rejecting{scripted: inner}
	req.Commander, req.MeasureSpend = cmdr, true
	if _, ref := Run(t.Context(), req); ref == nil || ref.Code != codeAgentSpawnFailed || cmdr.starts != 2 {
		t.Fatalf("run = %v after %d starts, want agent-spawn-failed after 2", ref, cmdr.starts)
	}
	assertNoReview(t, req, dir, "could not start agent")
}

func TestOneReviewAtATimeOnABundle(t *testing.T) {
	t.Parallel()
	req, cmdr, _ := oneReviewer(t, earlyReview, core.Result{}, nil)
	write, second := cmdr.write, &scripted{}
	cmdr.write = func() {
		write()
		other, rt := *req, *req.Runtime
		rt.Commander, other.Runtime = second, &rt
		_, ref := Run(t.Context(), &other)
		if ref == nil || ref.Code != "store-busy" || !strings.Contains(ref.Message, "another verdict run is reviewing") || second.calls != 0 {
			t.Errorf("a second run = %v after %d launches, want store-busy before any", ref, second.calls)
		}
	}
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("the first run = %v", ref)
	}
	if ref := recorded(t, req); ref != nil {
		t.Errorf("record = %v", ref)
	}
}

func TestTheMarkIsNamedBeforeTheMissingFile(t *testing.T) {
	t.Parallel()
	req, _, _ := oneReviewer(t, "", core.Result{ExitCode: 1}, nil)
	if _, ref := Run(t.Context(), req); ref == nil {
		t.Fatal("the run passed")
	}
	requireRef(t, recorded(t, req), readcommon.CodeReviewUnfinished, "claude exited 1")
}

// claude writes its file and crosses the limit with its closing sentence.
func TestAReviewerStoppedAtTheCostLimitLeavesNoReview(t *testing.T) {
	t.Parallel()
	for _, exit := range []int{0, 1} {
		req, cmdr, dir := oneReviewer(t, earlyReview, core.Result{ExitCode: exit, Stdout: claudeStopped}, nil)
		req.MaxCostUSD = "1.5"
		if _, ref := Run(t.Context(), req); ref == nil || ref.Code != codeRunCostLimit || cmdr.calls != 1 {
			t.Fatalf("exit %d: run = %v after %d launches, want %s", exit, ref, cmdr.calls, codeRunCostLimit)
		}
		assertNoReview(t, req, dir, "claude stopped at its limit before it finished")
	}
}

// A review with something to repair is none either when the limit leaves too
// little for the repair.
func TestNoReviewWithoutTheRepairItNeeds(t *testing.T) {
	t.Parallel()
	req, cmdr, dir := oneReviewer(t, strings.Replace(earlyReview, `"findings":[]`, `"findings":[{"path":"elsewhere.go","line":1}]`, 1),
		core.Result{Stdout: pricedAnswer("done", "0.99")}, nil)
	req.MaxCostUSD, req.RoundsRaw = "1", "2"
	if _, ref := Run(t.Context(), req); ref == nil || ref.Code != codeRunCostLimit || cmdr.calls != 1 {
		t.Fatalf("run = %v after %d launches, want %s after 1", ref, cmdr.calls, codeRunCostLimit)
	}
	assertNoReview(t, req, dir, "too little beside the $0.99")
}
