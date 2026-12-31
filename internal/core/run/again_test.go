package run

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/agentusage"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/spend"
)

// forgetful is a pair of finders and cross-checkers of which one, phase, ends
// without its file as often as it has answers to give in the chat.
type forgetful struct {
	*phaseCommander
	phase   string
	answers []core.Result
	prompts []string
	mu      sync.Mutex
}

func (f *forgetful) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if phase, ok := phaseOf(cmd); !ok || phase != f.phase {
		return f.phaseCommander.Run(ctx, cmd)
	}
	f.mu.Lock()
	n := len(f.prompts)
	f.prompts = append(f.prompts, cmd.Argv[len(cmd.Argv)-1])
	f.mu.Unlock()
	if n < len(f.answers) {
		return f.answers[n], nil
	}
	res, err := f.phaseCommander.Run(ctx, cmd)
	res.Stdout = pricedAnswer("done", "0.02")
	return res, err
}

func pricedAnswer(text, usd string, refusedPaths ...string) string {
	denials := []any{}
	for _, path := range refusedPaths {
		denials = append(denials, map[string]any{"tool_name": "Write", "tool_input": map[string]any{"file_path": path}})
	}
	body, err := json.Marshal(map[string]any{
		"type": "result", "is_error": false, "result": text, "total_cost_usd": json.Number(usd), "permission_denials": denials,
	})
	if err != nil {
		panic(err)
	}
	return string(body)
}

func forgetting(t *testing.T, phase string, answers ...core.Result) (*core.RunRequest, *forgetful, *collector) {
	t.Helper()
	req, inner := coordinatorFixture(t)
	cmdr, said := &forgetful{phaseCommander: inner, phase: phase, answers: answers}, &collector{}
	req.Commander, req.Progress = cmdr, said
	return req, cmdr, said
}

func TestAReviewerThatLeftNoFileIsLaunchedOnceMore(t *testing.T) {
	t.Parallel()
	const mistyped = "/tmp/verdict-snapshot-1-387-shop/.verdict/state/42/x-cross-1/verdicts.json"
	for name, tc := range map[string]struct {
		phase, says string
		first       core.Result
	}{
		"a finder said nothing": {
			phase: "x-finder-1", says: "claude exited 0 but wrote no .verdict/state/42/x-finder-1/review.json; starting it once more",
		},
		"a cross-checker was refused": {
			phase: "x-cross-1", first: core.Result{Stdout: pricedAnswer("permission denied", "0.06", mistyped)},
			says: "x-cross-1/verdicts.json (it was refused: Write " + mistyped + "); starting it once more",
		},
		"a cross-checker answered in the chat": {
			phase: "x-cross-2", first: core.Result{Stdout: pricedAnswer(`{"schema_version":"1","verdicts":[]}`, "0.06")},
			says: "x-cross-2/verdicts.json; starting it once more",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkLaunchedOnceMore(t, tc.phase, tc.first, tc.says)
		})
	}
}

func checkLaunchedOnceMore(t *testing.T, phase string, first core.Result, says string) {
	t.Helper()
	req, cmdr, said := forgetting(t, phase, first)
	if _, ref := TwoFinders(t.Context(), req); ref != nil || len(cmdr.prompts) != 2 {
		t.Fatalf("refusal %v after %d launches of %s, want a whole review after 2", ref, len(cmdr.prompts), phase)
	}
	if !strings.HasPrefix(cmdr.prompts[1], cmdr.prompts[0]) || !strings.Contains(cmdr.prompts[1], "ended without writing .verdict/") {
		t.Errorf("the second prompt = %q, want the first and what went wrong", cmdr.prompts[1])
	}
	if !slices.ContainsFunc(said.warns, func(w string) bool { return strings.HasSuffix(w, says) }) {
		t.Errorf("warnings = %q, want one that ends %q", said.warns, says)
	}
}

func TestAReviewerIsNotLaunchedAThirdTime(t *testing.T) {
	t.Parallel()
	req, cmdr, _ := forgetting(t, "x-finder-2",
		core.Result{Stdout: pricedAnswer("I wrote it.", "0.06")}, core.Result{Stdout: pricedAnswer("Done, it is above.", "0.06", "/etc/x")})
	_, ref := TwoFinders(t.Context(), req)
	if ref == nil || len(cmdr.prompts) != 2 {
		t.Fatalf("refusal %v after %d launches, want one after 2", ref, len(cmdr.prompts))
	}
	for _, want := range []string{
		"wrote no .verdict/state/42/x-finder-2/review.json, and neither did a second launch (it was refused: Write /etc/x)", "Done, it is above.",
	} {
		if !strings.Contains(ref.Message, want) {
			t.Errorf("message = %q, want %q in it", ref.Message, want)
		}
	}
}

func TestBothLaunchesOfAReviewerCount(t *testing.T) {
	t.Parallel()
	req, cmdr, dir := oneFinder(t, nil, "", pricedAnswer("nothing here", "0.06"))
	if _, ref := Run(t.Context(), req); ref == nil || cmdr.calls != 2 {
		t.Fatalf("refusal %v after %d launches, want one after 2", ref, cmdr.calls)
	}
	if total := spend.BundleTotal(dir); total.KnownUSD != "0.12" || total.UnknownCount != 0 {
		t.Errorf("bundle spend = %+v, want both launches", total)
	}
}

func TestTheLimitIsCheckedBeforeTheSecondLaunch(t *testing.T) {
	t.Parallel()
	const again = "; starting it once more"
	checkSecondLaunch(t, "0.05", false, 1, "; it is not started again: monthly spend ceiling $0.05 exceeded")
	checkSecondLaunch(t, "0.07", false, 2, again)
	checkSecondLaunch(t, "0.05", true, 2, again)
}

func checkSecondLaunch(t *testing.T, limit string, consent bool, launches int, says string) {
	t.Helper()
	req, cmdr, dir := oneFinder(t, &spend.Policy{MonthlyCap: limit}, "", pricedAnswer("nothing here", "0.06"))
	said := &collector{}
	req.Progress, req.ConsentOverBudget = said, consent
	want := codeNoArtifact
	if launches == 1 {
		want = codeSpendCapped // what stopped the review, and what a consent lifts
	}
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != want || cmdr.calls != launches || !strings.Contains(ref.Message, "nothing here") {
		t.Errorf("limit %s: refusal %v after %d launches, want %s after %d with the agent's words", limit, ref, cmdr.calls, want, launches)
	}
	if !strings.Contains(strings.Join(said.warns, "\n"), says) {
		t.Errorf("limit %s: warnings = %q, want %q", limit, said.warns, says)
	}
	if total := spend.BundleTotal(dir); total.UnknownCount != 0 {
		t.Errorf("limit %s: bundle spend = %+v, want it settled", limit, total)
	}
}

// TestALimitThatEndsTwoFindersIsTheirRefusal holds with one reviewer left
// without its file, and says what else is missing.
func TestALimitThatEndsTwoFindersIsTheirRefusal(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"x-finder-2", "x-cross-1"} {
		req, cmdr, _ := forgetting(t, phase, core.Result{Stdout: pricedAnswer("I forgot.", "0.06")})
		req.SpendReceipt, req.SpendPolicy = true, &spend.Policy{MonthlyCap: "0.05"}
		_, ref := TwoFinders(t.Context(), req)
		if ref == nil || ref.Code != codeSpendCapped || len(cmdr.prompts) != 1 || !strings.Contains(ref.Message, phase) {
			t.Errorf("%s: refusal %v after %d launches, want %s after 1", phase, ref, len(cmdr.prompts), codeSpendCapped)
		}
	}
}

// TestWhoeverAdmitsLaunchesAdmitsTheSecond is the loop, which writes one
// receipt for each launch under the number it is told.
func TestWhoeverAdmitsLaunchesAdmitsTheSecond(t *testing.T) {
	t.Parallel()
	req, cmdr, _ := oneFinder(t, nil, "", pricedAnswer("nothing here", "0.06"))
	req.SpendReceipt, req.MeasureSpend, req.RoundsRaw = false, true, "2"
	var admitted []int
	req.Admit = func(_ context.Context, attempt int) *core.RefusalError {
		admitted = append(admitted, attempt)
		return nil
	}
	got := &spent{}
	req.OnSpend = got.on
	if _, ref := Run(t.Context(), req); ref == nil || cmdr.calls != 2 {
		t.Fatalf("refusal %v after %d launches", ref, cmdr.calls)
	}
	if !slices.Equal(admitted, []int{1, 2}) || !slices.Equal(got.rows, []string{"1 0.06 measured", "2 0.06 measured"}) {
		t.Errorf("admitted %v, spend %q; want both launches under their own number", admitted, got.rows)
	}
}

func TestAnAgentThatFailedIsNotLaunchedAgain(t *testing.T) {
	t.Parallel()
	req, cmdr, _ := oneFinder(t, nil, "", pricedAnswer("nothing here", "0.06"))
	cmdr.res.ExitCode = 1
	if _, ref := Run(t.Context(), req); ref == nil || ref.Code != codeAgentFailed || cmdr.calls != 1 {
		t.Errorf("refusal %v after %d launches, want %s after 1", ref, cmdr.calls, codeAgentFailed)
	}
}

// TestAReviewerGetsOneSecondLaunchOverAllItsRounds leaves no file in round 1,
// writes a wrong one when launched again, and leaves none in round 2.
func TestAReviewerGetsOneSecondLaunchOverAllItsRounds(t *testing.T) {
	t.Parallel()
	root := repairFixture(t)
	cmdr := &sequenced{write: func(call int) {
		switch call {
		case 2:
			writeDoc(t, root, invalidDoc)
		case 3:
			ageReview(t, root, time.Hour)
		}
	}}
	_, ref := Run(t.Context(), repairRequest(root, cmdr, "3", &collector{}))
	if ref == nil || ref.Code != codeStaleArtifact || cmdr.calls != 3 {
		t.Fatalf("refusal %v after %d launches, want %s after 3", ref, cmdr.calls, codeStaleArtifact)
	}
	if strings.Contains(ref.Message, "second launch") {
		t.Errorf("message = %q, but round 2 had one launch", ref.Message)
	}
}

// TestAnOldFileHidesNothingOfTheSecondLaunch leaves the review of an earlier
// run where the agent should have written.
func TestAnOldFileHidesNothingOfTheSecondLaunch(t *testing.T) {
	t.Parallel()
	long := "/tmp/" + strings.Repeat("x", 200_000) + "/review.json"
	req, cmdr, _ := oneFinder(t, nil, "", pricedAnswer("I could not write it.", "0.06", long, long, long))
	writeDoc(t, req.RepoRootPath(), validDoc)
	ageReview(t, req.RepoRootPath(), time.Hour)
	said := &collector{}
	req.Progress = said
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != codeStaleArtifact || cmdr.calls != 2 {
		t.Fatalf("refusal %v after %d launches, want %s after 2", ref, cmdr.calls, codeStaleArtifact)
	}
	for _, want := range []string{", and neither did a second launch (it was refused: Write /tmp/x", "/review.json)", "I could not write it."} {
		if !strings.Contains(ref.Message, want) {
			t.Errorf("message lacks %q: %.900s", want, ref.Message)
		}
	}
	if size := len(ref.Message) + len(strings.Join(said.warns, "")); size > 6000 {
		t.Errorf("three long paths print %d bytes", size)
	}
}

// TestBooksOfOneReviewerAreNoEvidence writes the receipt before a further
// launch while another reviewer's phase is checked: the file it goes through
// is no change to the evidence.
func TestBooksOfOneReviewerAreNoEvidence(t *testing.T) {
	t.Parallel()
	req, _ := coordinatorFixture(t)
	dir := bundleDir(req.RepoRootPath())
	st := &state{req: req, meter: &meter{}, receiptID: "exec-1@a"}
	st.meter.add(agentusage.Measurement{USD: "0.06"})
	c := &coordinator{st: st, dir: dir, snapshot: executionSnapshot{}}
	if ref := c.snapshot.bindInputs(dir); ref != nil {
		t.Fatal(ref)
	}
	written := make(chan *core.RefusalError, 1)
	go func() {
		var ref *core.RefusalError
		for range 200 {
			ref = cmp.Or(ref, st.noteSpentSoFar(t.Context(), dir))
		}
		written <- ref
	}()
	if ref := checkUntil(c, written); ref != nil {
		t.Errorf("a receipt being written ends the execution: %v", ref)
	}
}

func checkUntil(c *coordinator, written <-chan *core.RefusalError) (changed *core.RefusalError) {
	for {
		select {
		case ref := <-written:
			return cmp.Or(changed, ref)
		default:
			changed = cmp.Or(changed, c.check())
		}
	}
}
