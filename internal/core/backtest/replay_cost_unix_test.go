//go:build unix

package backtest

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Claude says what it cost in its output, and no cost.json has it.
func TestReplayCountsWhatVerdictMeasured(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "measured", "0.08")
	data := runReplayOK(t, f.request(t, nil)).Data
	if spent := data.Budgets.SpentUSD; spent == nil || *spent != 0.16 || data.Budgets.Unpriced != 0 {
		t.Errorf("budgets = %+v, want $0.16 and nothing unknown", data.Budgets)
	}
	if !slices.Contains(f.rec.lines, "spend: $0.16 over 2 reviews") {
		t.Errorf("human lines = %q, want the sum", f.rec.lines)
	}
	if stored := storedPR(t, f, 2); stored.CostUSD == nil || *stored.CostUSD != 0.08 {
		t.Errorf("stored cost = %v, want 0.08", stored.CostUSD)
	}
}

func TestReplayHoldsItsBudgetAgainstWhatVerdictMeasured(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "measured", "0.6")
	data := runReplayOK(t, f.request(t, upToADollar)).Data
	if data.StopReason != stopBudgetUSD || f.launches(t) != 1 {
		t.Errorf("stop reason = %q after %d launches, want %q after one", data.StopReason, f.launches(t), stopBudgetUSD)
	}
}

// A review that failed was paid for all the same, also when it is tried again.
func TestReplayCountsWhatAFailedReviewCost(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "measured-exit", "0.6")
	failed := runReplayOK(t, f.request(t, upToADollar)).Data
	requireSpent(t, failed, 0.6)
	if stored := storedPR(t, f, 1); stored.Status != agentFailedCode || stored.CostUSD == nil {
		t.Errorf("stored row = %+v, want the failure with its cost", stored)
	}
	stopped := runReplayOK(t, f.request(t, upToADollar)).Data
	requireSpent(t, stopped, 0.6)
	if len(stopped.PRs) != 0 || f.launches(t) != 1 {
		t.Errorf("tried again = %+v after %d launches, want none for the same $1", stopped, f.launches(t))
	}
	f.plant(t, "measured", "0.3")
	again := runReplayOK(t, f.request(t, nil)).Data
	requireSpent(t, again, 1.2)
	if first := again.PRs[0]; first.Status != statusOKCode || *first.CostUSD != 0.9 {
		t.Errorf("tried again = %+v, want what both launches cost", first)
	}
}

func upToADollar(r *ReplayRequest) { r.BudgetRaw = "1" }

func requireSpent(t *testing.T, data *ReplayData, want float64) {
	t.Helper()
	if spent := data.Budgets.SpentUSD; spent == nil || *spent != want {
		t.Fatalf("budgets = %+v (%s), want $%v spent", data.Budgets, data.StopReason, want)
	}
}

// What a failed review cost stays known when the next try of the run does not
// get as far as the agent, or finds the bundle gone.
func TestReplayForgetsNoCostOfAnEarlierTry(t *testing.T) {
	t.Parallel()
	for name, meanwhile := range map[string]func(t *testing.T, f *replayFixture){
		"a try without a review": tryWithoutReview,
		"the bundle is gone":     removeBundles,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			requireRemembered(t, meanwhile)
		})
	}
}

func requireRemembered(t *testing.T, meanwhile func(*testing.T, *replayFixture)) {
	t.Helper()
	f := newReplayFixture(t)
	f.plant(t, "measured-exit", "0.6")
	requireSpent(t, runReplayOK(t, f.request(t, nil)).Data, 1.2)
	meanwhile(t, f)
	requireSpent(t, runReplayOK(t, f.request(t, upToADollar)).Data, 1.2)
	if f.launches(t) != 2 {
		t.Errorf("%d launches, want no more than the two before", f.launches(t))
	}
	f.plant(t, "measured", "0.3")
	again := runReplayOK(t, f.request(t, nil)).Data
	requireSpent(t, again, 1.8)
	if first := again.PRs[0]; *first.CostUSD != 0.9 {
		t.Errorf("row = $%v, want $0.9 for both launches", *first.CostUSD)
	}
}

func tryWithoutReview(t *testing.T, f *replayFixture) {
	t.Helper()
	data := runReplayOK(t, f.request(t, func(r *ReplayRequest) { r.Runtime.Env["REVIEW_MAX_BYTES"] = "10" })).Data
	requireSpent(t, data, 1.2)
	if data.PRs[0].Status != "diff-too-large" {
		t.Fatalf("row = %+v, want it refused before its review", data.PRs[0])
	}
}

func removeBundles(t *testing.T, f *replayFixture) {
	t.Helper()
	bundles, err := filepath.Glob(filepath.Join(f.repo.dir, ".verdict", "state", "local-bt-*"))
	if err != nil || len(bundles) != 2 {
		t.Fatalf("bundles = %q, %v", bundles, err)
	}
	for _, dir := range bundles {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
}
