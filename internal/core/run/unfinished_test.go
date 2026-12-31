package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
		"it left processes":    {res: core.Result{Unended: true}, code: codeAgentFailed, says: "left processes running"},
		"its end is not known": {err: errors.New("wait: lost"), code: codeAgentSpawnFailed, says: "wait: lost"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req, _, dir := oneReviewer(t, earlyReview, tc.res, tc.err)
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

// A reviewer that ends before it wrote anything takes a finished review of an
// earlier run away only where something may still write to it.
func TestAnUntouchedEarlierReviewStillCounts(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err    error
		res    core.Result
		counts bool
	}{
		"it failed":            {res: core.Result{ExitCode: 1}, counts: true},
		"it ran out of time":   {res: core.Result{ExitCode: -1, TimedOut: true}, counts: true},
		"it left processes":    {res: core.Result{Unended: true}},
		"its end is not known": {err: errors.New("wait: lost")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req, _, dir := oneReviewer(t, "", tc.res, tc.err)
			writeUnder(t, dir, reviewFile, earlyReview)
			checkEarlierReview(t, req, tc.counts)
		})
	}
}

func checkEarlierReview(t *testing.T, req *core.RunRequest, counts bool) {
	t.Helper()
	said := &collector{}
	req.Progress = said
	if _, ref := Run(t.Context(), req); ref == nil {
		t.Fatal("the run passed")
	}
	told := strings.Contains(strings.Join(said.warns, "\n"),
		"the earlier review in .verdict/state/local-unfinished/review.json is unchanged and still counts")
	if ref := recorded(t, req); (ref == nil) != counts || told != counts {
		t.Errorf("record = %v, said so: %v; want the earlier review to count: %v", ref, told, counts)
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
