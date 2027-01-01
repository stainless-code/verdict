package run

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/stainless-code/verdict/internal/agentusage"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/spend"
)

// claudeStopped is how claude 2.1.358 ends itself at --max-budget-usd.
const claudeStopped = `{"type":"result","subtype":"error_max_budget_usd","is_error":true,"terminal_reason":"budget_exhausted",` +
	`"errors":["Reached maximum budget ($1.5)"],"total_cost_usd":1.6}`

// pricing is a pair of finders and cross-checkers that say what each launch
// cost. stops names the phase whose first launch ends at its own limit, once
// the second finder has started with its part too.
type pricing struct {
	*phaseCommander
	limits map[string][]string
	second chan struct{}
	each   string
	stops  string
	mu     sync.Mutex
}

func (p *pricing) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	phase, _ := phaseOf(cmd)
	p.mu.Lock()
	first := len(p.limits[phase]) == 0
	p.limits[phase] = append(p.limits[phase], limitOf(cmd.Argv))
	if first && phase == "x-finder-2" {
		close(p.second)
	}
	p.mu.Unlock()
	if first && phase == p.stops {
		select {
		case <-p.second:
		case <-ctx.Done():
		}
		return core.Result{ExitCode: 1, Stdout: claudeStopped}, nil
	}
	res, err := p.phaseCommander.Run(ctx, cmd)
	res.Stdout = pricedAnswer("done", p.each)
	return res, err
}

func limitOf(argv []string) string {
	if at := slices.Index(argv, "--max-budget-usd"); at >= 0 {
		return argv[at+1]
	}
	return "none"
}

func pricedPair(t *testing.T, limit, each, stops string) (*core.RunRequest, *pricing) {
	t.Helper()
	req, inner := coordinatorFixture(t)
	cmdr := &pricing{phaseCommander: inner, limits: map[string][]string{}, second: make(chan struct{}), each: each, stops: stops}
	req.Commander, req.MaxCostUSD = cmdr, limit
	return req, cmdr
}

func (p *pricing) requireLimits(t *testing.T, want map[string][]string) {
	t.Helper()
	for _, phase := range []string{"x-finder-1", "x-finder-2", "x-cross-1", "x-cross-2"} {
		if !slices.Equal(p.limits[phase], want[phase]) {
			t.Errorf("%s was launched with the limits %q, want %q", phase, p.limits[phase], want[phase])
		}
	}
}

// Two reviewers that work at the same time get half each of what is left, so
// that together they stay below the limit.
func TestReviewersShareTheCostLimit(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ limit, finder, cross string }{
		"a limit": {limit: "3", finder: "1.5", cross: "0.5"}, "no limit": {finder: "none", cross: "none"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req, cmdr := pricedPair(t, tc.limit, "1", "")
			if _, ref := TwoFinders(t.Context(), req); ref != nil {
				t.Fatal(ref)
			}
			cmdr.requireLimits(t, map[string][]string{
				"x-finder-1": {tc.finder}, "x-finder-2": {tc.finder}, "x-cross-1": {tc.cross}, "x-cross-2": {tc.cross},
			})
		})
	}
}

// One reviewer stops at its limit: nothing further is paid for, the finished
// one is kept, and the resumed run has the whole limit again.
func TestAReviewerAtItsLimitLeavesTheOtherToResume(t *testing.T) {
	t.Parallel()
	req, cmdr := pricedPair(t, "3", "1", "x-finder-1")
	resp, ref := TwoFinders(t.Context(), req)
	requireSays(t, ref, codeRunCostLimit, "claude stopped at its limit before it finished: --max-cost-usd 3 left it $1.5, and it has cost $1.6",
		"This run has cost $2.6 in all.", "a resumed one too", "continue it with --resume",
		"x-cross-1 run-cost-limit: another reviewer ended at its limit, and a check without it would not be whole: claude is not started")
	if strings.Contains(ref.Message, "used up") {
		t.Errorf("$2.6 of $3 is not used up:\n%s", ref.Message)
	}
	if resp == nil || !resp.Resumable {
		t.Errorf("response = %+v, want one to resume", resp)
	}
	cmdr.requireLimits(t, map[string][]string{"x-finder-1": {"1.5"}, "x-finder-2": {"1.5"}})
	req.Resume = true
	if _, ref := TwoFinders(t.Context(), req); ref != nil {
		t.Fatalf("resumed: %v", ref)
	}
	cmdr.requireLimits(t, map[string][]string{
		"x-finder-1": {"1.5", "3"}, "x-finder-2": {"1.5"}, "x-cross-1": {"1"}, "x-cross-2": {"1"},
	})
}

func TestNoCrossCheckWithoutMoneyLeft(t *testing.T) {
	t.Parallel()
	req, cmdr := pricedPair(t, "3", "1.5", "")
	_, ref := TwoFinders(t.Context(), req)
	requireSays(t, ref, codeRunCostLimit, "--max-cost-usd 3 is used up: claude is not started",

		"This run has cost $3 in all.", "continue it with --resume")
	cmdr.requireLimits(t, map[string][]string{"x-finder-1": {"1.5"}, "x-finder-2": {"1.5"}})
}

// The checker that is done leaves its part to the one that has to answer again:
// half of the $0.40 would be too little for it.
func TestACheckerThatIsDoneLeavesItsPart(t *testing.T) {
	t.Parallel()
	req, cmdr := pricedPair(t, "4.4", "1", "")
	cmdr.crossRepair, req.RoundsRaw = true, "3"
	if _, ref := TwoFinders(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	cmdr.requireLimits(t, map[string][]string{
		"x-finder-1": {"2.2"}, "x-finder-2": {"2.2"}, "x-cross-1": {"1.2", "0.4"}, "x-cross-2": {"1.2"},
	})
}

func requireSays(t *testing.T, ref *core.RefusalError, code string, says ...string) {
	t.Helper()
	if ref == nil || ref.Code != code {
		t.Fatalf("refusal = %v, want %s", ref, code)
	}
	for _, want := range says {
		if !strings.Contains(ref.Message, want) {
			t.Errorf("message does not say %q:\n%s", want, ref.Message)
		}
	}
}

// halves are two reviewers at work, each with half of a dollar.
func halves(t *testing.T) (*state, *purse, *purse) {
	t.Helper()
	st := &state{req: &core.RunRequest{MaxCostUSD: "1"}, meter: &meter{}}
	one, two := &launchArgs{}, &launchArgs{}
	st.shareCost([]*launchArgs{one, nil, two})
	return st, one.purse, two.purse
}

func (p *purse) cost(st *state, usd string) { p.costAnd(st, usd, false) }

func (p *purse) costAnd(st *state, usd string, over bool) {
	p.settle(func() (agentusage.Measurement, bool) {
		measured := agentusage.Measurement{USD: usd}
		st.meter.add(measured)
		return measured, true
	}, over)
}

func requireShare(t *testing.T, ref *core.RefusalError, p *purse, want string) {
	t.Helper()
	if got := spend.FormatRat(p.share); ref != nil || got != want {
		t.Errorf("draw = %v with $%s, want $%s", ref, got, want)
	}
}

func TestALaterLaunchGetsAllThatIsLeft(t *testing.T) {
	t.Parallel()
	st, one, two := halves(t)
	requireShare(t, one.draw(st), one, "0.5")
	two.cost(st, "0.1")
	one.cost(st, "0.3")
	requireShare(t, one.draw(st), one, "0.3") // the other may go on, so it keeps as much
	one.cost(st, "0.2")
	two.leave()
	requireShare(t, one.draw(st), one, "0.4")
}

func TestALaunchWaitsForWhatTheOtherReviewerHolds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		st, one, two := halves(t)
		one.cost(st, "0.5")
		var ref *core.RefusalError
		drawn := false
		go func() { ref, drawn = one.draw(st), true }()
		synctest.Wait()
		if drawn {
			t.Fatalf("draw = %v while the other reviewer holds all that is left", ref)
		}
		two.cost(st, "0.1")
		two.leave()
		synctest.Wait()
		requireShare(t, ref, one, "0.4")
	})
}

// A reviewer between two launches may end and leave its part, so nobody is
// refused before it has. When both wait for each other, one of them goes.
func TestALaunchWaitsForAReviewerThatMayEnd(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		st, one, two := halves(t)
		one.cost(st, "0.42")
		two.cost(st, "0.42")
		var ref *core.RefusalError
		drawn := false
		go func() { ref, drawn = one.draw(st), true }()
		synctest.Wait()
		if drawn {
			t.Fatalf("draw = %v while the other reviewer may still end", ref)
		}
		if ref := two.draw(st); ref == nil {
			t.Fatal("both reviewers go on with too little for each")
		}
		two.leave()
		synctest.Wait()
		requireShare(t, ref, one, "0.16")
	})
}

// The second reviewer starts late, and the first has gone over its part.
func TestAPartThatIsSpentAlreadyIsNoPart(t *testing.T) {
	t.Parallel()
	for cost, want := range map[string]string{"0.5": "0.5", "0.7": "0.3", "1": ""} {
		st, one, two := halves(t)
		one.cost(st, cost)
		one.leave()
		ref := two.draw(st)
		if want != "" {
			requireShare(t, ref, two, want)
		} else if ref == nil || !strings.Contains(ref.Message, "used up") {
			t.Errorf("after $%s of $1: draw = %v, want none", cost, ref)
		}
	}
}

// A reviewer that ended at its limit starts nothing more, so it keeps no part
// for itself while it winds up.
func TestAReviewerAtItsLimitKeepsNoPart(t *testing.T) {
	t.Parallel()
	st, one, two := halves(t)
	one.costAnd(st, "0.6", true)
	requireShare(t, two.draw(st), two, "0.4")
}

// Should it start once more after all, its part counts again.
func TestAReviewerThatDrawsAgainKeepsItsPart(t *testing.T) {
	t.Parallel()
	st, one, two := halves(t)
	one.costAnd(st, "0.2", true)
	two.cost(st, "0.1")
	requireShare(t, one.draw(st), one, "0.35")
	requireShare(t, two.draw(st), two, "0.35")
}

// The other one need not wait for it either.
func TestNobodyWaitsForAReviewerAtItsLimit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		st, one, two := halves(t)
		two.cost(st, "0.5")
		var ref *core.RefusalError
		go func() { ref = two.draw(st) }()
		synctest.Wait()
		one.costAnd(st, "0.48", true)
		synctest.Wait()
		defer one.leave()
		if ref == nil || !strings.Contains(ref.Message, "leaves $0.02 for the next launch") {
			t.Errorf("draw = %v, want a refusal at once", ref)
		}
	})
}

// Without its cost the second start could not be held to the limit.
func TestAnAgentThatRejectsTheCostFlagIsNotStartedAgain(t *testing.T) {
	t.Parallel()
	agent := &flagRejecter{out: fenced(salvagedFinding)}
	req := request(fixtureRoot(t), agent)
	req.MaxCostUSD = "1"
	_, ref := Run(t.Context(), req)
	requireSays(t, ref, codeBudgetUnpriceable, "claude rejected --output-format", "--max-cost-usd 1 cannot be held, so it is not started again", "or drop the cap")
	if len(agent.argvs) != 1 {
		t.Errorf("%d launches, want 1: %q", len(agent.argvs), agent.argvs)
	}
}

// An agent names the fields of its review as it likes.
func TestWhatIsStillToRepairIsOneLine(t *testing.T) {
	t.Parallel()
	rep := &core.RunRepair{Attempts: []core.RunAttempt{{Problems: []core.Problem{
		{Level: core.ProblemLevelError, Path: "extra\nerror: made up", Message: "unknown field"},
	}}}}
	got := unrepaired(&core.RefusalError{Message: "used up"}, &launchArgs{artifact: "review.json"}, rep).Message
	if lines := strings.Split(got, "\n"); len(lines) != 2 || !strings.HasPrefix(lines[1], "still to repair in review.json: extra") {
		t.Errorf("message = %q, want the refusal and one line of problems", got)
	}
}

// oneFinder's agent leaves no file and says each time that it cost 0.06.
func TestTheCostLimitIsCheckedBeforeEachLaunch(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		limit, out, code string
		says             []string
		calls            int
	}{
		"used up": {
			limit: "0.05", out: pricedAnswer("nothing here", "0.06"), code: codeRunCostLimit, calls: 1,
			says: []string{
				"--max-cost-usd 0.05 is used up: claude is not started again. " +
					"This run has cost $0.06 in all.", "claude exited 0 but wrote no", "nothing here",
			},
		},
		"too little for one more": {
			limit: "0.07", out: pricedAnswer("nothing here", "0.06"), code: codeRunCostLimit, calls: 1,
			says: []string{"--max-cost-usd 0.07 leaves $0.01 for the next launch, too little beside the $0.06 that one has cost on average: claude is not started again"},
		},
		"room for one more": {limit: "0.08", out: pricedAnswer("nothing here", "0.06"), code: codeNoArtifact, calls: 2},
		"cost not told": {
			limit: "5", out: "no price in here", code: codeRunCostLimit, calls: 1,
			says: []string{"a launch did not say what it cost, so --max-cost-usd 5 cannot be held: claude is not started again"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req, cmdr, _ := oneFinder(t, nil, "", tc.out)
			req.MaxCostUSD = tc.limit
			_, ref := Run(t.Context(), req)
			requireSays(t, ref, tc.code, tc.says...)
			requireFittingAdvice(t, ref)
			if cmdr.calls != tc.calls {
				t.Errorf("%d launches, want %d", cmdr.calls, tc.calls)
			}
		})
	}
}

func requireFittingAdvice(t *testing.T, ref *core.RefusalError) {
	t.Helper()
	advice := ref.Message + core.RefusalHint(ref)
	if ref.CostUnknown && strings.Contains(advice, "raise it") || ref.CostUnknown != strings.Contains(advice, "a higher limit does not help") {
		t.Errorf("the advice does not fit the cause:\n%s", advice)
	}
}

func TestTheSecondLaunchGetsWhatIsLeft(t *testing.T) {
	t.Parallel()
	req, cmdr, _ := oneFinder(t, nil, "", pricedAnswer("nothing here", "0.06"))
	req.MaxCostUSD = "0.1"
	if _, ref := Run(t.Context(), req); ref == nil || limitOf(cmdr.cmd.Argv) != "0.04" {
		t.Errorf("second launch: %q, want it limited to 0.04", cmdr.cmd.Argv[:len(cmdr.cmd.Argv)-1])
	}
}

func TestClaudeEndsItselfAtTheLimit(t *testing.T) {
	t.Parallel()
	req, cmdr, dir := oneFinder(t, nil, "", claudeStopped)
	cmdr.res.ExitCode, req.MaxCostUSD = 1, "1.5"
	_, ref := Run(t.Context(), req)
	requireSays(t, ref, codeRunCostLimit, "claude stopped at its limit before it finished", "it has cost $1.6. This run has cost $1.6 in all.")
	if total := spend.BundleTotal(dir); cmdr.calls != 1 || total.KnownUSD != "1.6" {
		t.Errorf("%d launches, recorded %+v; want one and its whole cost", cmdr.calls, total)
	}
	cmdr.calls, req.MaxCostUSD = 0, ""
	if _, ref := Run(t.Context(), req); ref == nil || ref.Code != codeAgentFailed {
		t.Errorf("without --max-cost-usd: %v, want %s: the limit is not verdict's", ref, codeAgentFailed)
	}
}

func TestTheCostLimitHoldsRepairRoundsToo(t *testing.T) {
	t.Parallel()
	req, cmdr, _ := oneFinder(t, nil, "", pricedAnswer("written", "0.06"))
	cmdr.write = func() { writeDoc(t, req.RepoRootPath(), invalidDoc) }
	req.RoundsRaw, req.MaxCostUSD = "3", "0.05"
	_, ref := Run(t.Context(), req)
	requireSays(t, ref, codeRunCostLimit, "--max-cost-usd 0.05 is used up: claude is not started again", "This run has cost $0.06 in all.",
		"still to repair in .verdict/state/42/review.json: ", "quote does not match full.diff at elsewhere.txt:1")
	if cmdr.calls != 1 {
		t.Errorf("%d launches, want 1", cmdr.calls)
	}
}

func TestALimitThatCannotHoldStartsNothing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		agent, limit, code, says string
		pass                     []string
	}{
		"zero":        {limit: "0", code: codeBadFlags, says: "--max-cost-usd must be a positive dollar amount, got '0'"},
		"below zero":  {limit: "-1", code: codeBadFlags, says: "got '-1'"},
		"no number":   {limit: "5usd", code: codeBadFlags, says: "got '5usd'"},
		"two limits":  {limit: "5", pass: []string{"--max-budget-usd=9"}, code: codeBadFlags, says: "pass one of the two"},
		"no price":    {agent: "codex", limit: "5", code: codeBudgetUnpriceable, says: "--max-cost-usd 5 cannot be held"},
		"own format":  {limit: "5", pass: []string{"--output-format", "text"}, code: codeBudgetUnpriceable, says: "cannot be held"},
		"no cost out": {agent: "gemini", limit: "5", code: codeBudgetUnpriceable, says: "cannot be held"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req, cmdr, _ := oneFinder(t, nil, "", pricedAnswer("nothing here", "0.06"))
			req.MaxCostUSD, req.PassThrough, req.AllowAgentShell, req.AllowAgentTooling = tc.limit, tc.pass, true, true
			req.Agent = cmp.Or(tc.agent, req.Agent)
			_, ref := Run(t.Context(), req)
			requireSays(t, ref, tc.code, tc.says)
			if cmdr.calls != 0 {
				t.Errorf("%d launches, want none", cmdr.calls)
			}
		})
	}
}

func TestAnAgentWithoutALimitOfItsOwnIsNamed(t *testing.T) {
	t.Parallel()
	const line = "opencode has no cost limit of its own, so --max-cost-usd is checked only before each launch"
	for limit, want := range map[string]int{"5": 1, "": 0} {
		if got := warnedBefore(t, limit, "", "opencode", nil, line); got != want {
			t.Errorf("limit %q: %d such warnings, want %d", limit, got, want)
		}
	}
}

func TestAMonthlyLimitInCISaysWhatItIsWorth(t *testing.T) {
	t.Parallel()
	const line = "your monthly limit of $5 counts only what this runner has recorded"
	for _, tc := range []struct {
		monthly, ci string
		want        int
	}{{"5", "true", 1}, {"5", "1", 1}, {"5", "", 0}, {"5", "false", 0}, {"", "true", 0}} {
		if got := warnedBefore(t, "", tc.monthly, "claude", map[string]string{"CI": tc.ci}, line); got != tc.want {
			t.Errorf("monthly limit %q with CI=%q: %d such warnings, want %d", tc.monthly, tc.ci, got, tc.want)
		}
	}
}

// warnedBefore counts the warnings that begin with line and came before the
// agent did.
func warnedBefore(t *testing.T, limit, monthly, agent string, env map[string]string, line string) int {
	t.Helper()
	req, cmdr, _ := oneFinder(t, &spend.Policy{MonthlyCap: monthly}, "", pricedAnswer("nothing here", "0.06"))
	req.Agent, req.MaxCostUSD = agent, limit
	maps.Copy(req.Env, env)
	said, before := &collector{}, 0
	req.Progress = said
	cmdr.write = func() {
		before = len(slices.DeleteFunc(slices.Clone(said.warns), func(w string) bool { return !strings.HasPrefix(w, line) }))
	}
	if _, ref := Run(t.Context(), req); ref == nil || cmdr.calls == 0 {
		t.Fatalf("refusal %v after %d launches, want an agent that left no file", ref, cmdr.calls)
	}
	return before
}

func TestAReviewWithALimitSaysWhatItCost(t *testing.T) {
	t.Parallel()
	for answer, want := range map[string]string{
		pricedAnswer("done", "0.25"): "» cost: $0.25 of --max-cost-usd 1",
		pricedAnswer("done", "5"):    "this review cost $5, more than --max-cost-usd 1",
		"done":                       "the agent reported no cost for a launch, so --max-cost-usd 1 could not be checked",
	} {
		req, _, _ := oneReviewer(t, earlyReview, core.Result{Stdout: answer}, nil)
		said := &collector{}
		req.Progress, req.MaxCostUSD = said, "1"
		if _, ref := Run(t.Context(), req); ref != nil {
			t.Fatal(ref)
		}
		if last := strings.Join(append(said.human, said.warns...), "\n"); strings.Count(last, want) != 1 {
			t.Errorf("said %q, want one line %q", last, want)
		}
	}
}

func TestAnOwnOutputFormatIsWarnedAbout(t *testing.T) {
	t.Parallel()
	const says = "with your own --output-format verdict cannot see that claude broke off"
	for _, tc := range []struct {
		pass []string
		want int
	}{{[]string{"--output-format", "json"}, 1}, {[]string{"--output-format=text"}, 1}, {[]string{"--model", "opus"}, 0}} {
		req, _, _ := oneReviewer(t, earlyReview, core.Result{}, nil)
		said := &collector{}
		req.Progress, req.PassThrough = said, tc.pass
		if _, ref := Run(t.Context(), req); ref != nil {
			t.Fatal(ref)
		}
		if got := strings.Count(strings.Join(said.warns, "\n"), says); got != tc.want {
			t.Errorf("%q: %d such warnings in %q, want %d", tc.pass, got, said.warns, tc.want)
		}
	}
}

func TestTwoReviewersWarnOnceAboutAnOwnOutputFormat(t *testing.T) {
	t.Parallel()
	req, _ := pricedPair(t, "", "0.1", "none")
	req.FindersRaw = "2"
	said := &collector{}
	req.Progress, req.PassThrough = said, []string{"--output-format=json"}
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	if got := strings.Count(strings.Join(said.warns, "\n"), "with your own --output-format"); got != 1 {
		t.Errorf("%d such warnings in %q, want 1", got, said.warns)
	}
}
