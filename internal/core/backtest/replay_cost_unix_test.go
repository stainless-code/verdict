//go:build unix

package backtest

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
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
		t.Fatalf("$%v spent (%s), want $%v; rows %v", optionalFloat(spent), data.StopReason, want, rowCosts(data))
	}
}

// What a failed review cost stays known when the next try of the run does not
// get as far as the agent, or finds the bundle gone.
func TestReplayForgetsNoCostOfAnEarlierTry(t *testing.T) {
	t.Parallel()
	for name, meanwhile := range map[string]func(t *testing.T, f *replayFixture){
		"a try without a review": tryWithoutReview,
		"the bundle is gone":     removeBundles,
		"the run was killed":     removeRows,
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

// removeRows leaves what a run does that is killed while its agent works: the
// receipts in the bundles, and no row.
func removeRows(t *testing.T, f *replayFixture) {
	t.Helper()
	for n := 1; n <= 2; n++ {
		if err := os.Remove(rowPath(f, n)); err != nil {
			t.Fatal(err)
		}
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

// The estimate that an agent writes into cost.json does not grow as verdict's
// receipts do. The next try overwrites it, or leaves it, or has it moved away
// with the rest of an older execution. What it said was paid all the same.
func TestReplayAddsTheEstimatesOfAllTries(t *testing.T) {
	t.Parallel()
	t.Run("in place", func(t *testing.T) {
		t.Parallel()
		bundle := requireSums(t, func(*testing.T, string) {})
		requireMovedAway(t, bundle, 0)
	})
	t.Run("superseded", func(t *testing.T) {
		t.Parallel()
		bundle := requireSums(t, leaveAnExecution)
		requireMovedAway(t, bundle, 3)
	})
}

func requireSums(t *testing.T, between func(t *testing.T, bundle string)) (bundle string) {
	t.Helper()
	f := newReplayFixture(t)
	bundle = filepath.Join(f.repo.dir, ".verdict", "state", "local-bt-1-"+replayTestRun)
	for _, try := range []struct {
		mode, price string
		sum         float64
	}{
		{mode: "estimate-exit", price: "0.6", sum: 0.6},
		{mode: "exit", sum: 0.6},
		{mode: "estimate-exit", price: "0.2", sum: 0.8},
		{mode: "estimate-exit", price: "0.2", sum: 1},
		{mode: "measured-exit", price: "0.1", sum: 1.1},
		{mode: "write", price: "0.3", sum: 1.4},
	} {
		f.plant(t, try.mode, try.price)
		row := runReplayOK(t, f.request(t, oneReview)).Data.PRs[0]
		if row.CostUSD == nil || *row.CostUSD != try.sum {
			t.Fatalf("after %s with %q the row is $%v, want $%v", try.mode, try.price, optionalFloat(row.CostUSD), try.sum)
		}
		between(t, bundle)
	}
	return bundle
}

func oneReview(r *ReplayRequest) { r.MaxReviewsRaw = "1" }

// leaveAnExecution is a folder that a run with two reviewers leaves. The next
// run moves it away, and cost.json with it.
func leaveAnExecution(t *testing.T, bundle string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(bundle, "x-finder-1"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func requireMovedAway(t *testing.T, bundle string, want int) {
	t.Helper()
	moved, err := filepath.Glob(filepath.Join(bundle, "x-superseded", "*", "cost.json"))
	if err != nil || len(moved) != want {
		t.Errorf("moved away: %q (%v), want %d estimates", moved, err, want)
	}
}

// A sum that lacks a launch is never read as the whole, also not from a row
// that an earlier run stored.
func TestReplayKeepsInMindThatACostIsIncomplete(t *testing.T) {
	t.Parallel()
	for name, meanwhile := range map[string]func(*testing.T, *replayFixture){
		"the bundle is there": func(*testing.T, *replayFixture) {},
		"the bundle is gone":  removeBundles,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newReplayFixture(t)
			f.plant(t, "exit", "")
			runReplayOK(t, f.request(t, nil))
			meanwhile(t, f)
			f.plant(t, "measured", "0.3")
			requireAtLeast(t, f, "made")
			requireAtLeast(t, f, "used again")
			if f.launches(t) != 4 {
				t.Errorf("%d launches, want none for the rows that are there", f.launches(t))
			}
		})
	}
}

func requireAtLeast(t *testing.T, f *replayFixture, rows string) {
	t.Helper()
	f.rec.lines = nil
	resp := runReplayOK(t, f.request(t, nil))
	requireSpent(t, resp.Data, 0.6)
	if got := strings.Count(strings.Join(resp.Warnings, "\n"), "is incomplete"); got != 2 {
		t.Errorf("rows %s: %d warnings, want one for each: %q", rows, got, resp.Warnings)
	}
	if !slices.Contains(f.rec.lines, "spend: ≥ $0.60 over 2 reviews (2 incomplete)") {
		t.Errorf("rows %s: human lines = %q, want a lower bound", rows, f.rec.lines)
	}
}

func TestReplayShowsWhatEarlierTriesCost(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "measured-exit", "0.6")
	runReplayOK(t, f.request(t, nil))
	f.rec.lines = nil
	runReplayOK(t, f.request(t, upToADollar))
	if !slices.Contains(f.rec.lines, "spend: $1.20 in earlier tries (no reviews)") {
		t.Errorf("human lines = %q, want what was spent before", f.rec.lines)
	}
}

// A launch that was killed after a try with a price leaves a receipt without
// one, and the row of the try before.
func TestReplayMarksACostThatLacksAKilledLaunch(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "measured-exit", "0.6")
	runReplayOK(t, f.request(t, oneReview))
	before := storedPR(t, f, 1)
	f.plant(t, "exit", "")
	runReplayOK(t, f.request(t, oneReview))
	writeTestFile(t, rowPath(f, 1), jq.Pretty(before))
	f.plant(t, "measured", "0.5")
	requireSpent(t, runReplayOK(t, f.request(t, oneReview)).Data, 1.1)
	if row := storedPR(t, f, 1); !row.CostIncomplete {
		t.Errorf("row = %+v, want it marked", row)
	}
}

// A run that is mined anew under the same name can have other changes in the
// same places. What was spent on those is none of its cost.
func TestReplayTakesNoCostFromAnotherReviewsBundle(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "measured-exit", "0.6")
	runReplayOK(t, f.request(t, nil))
	removeRows(t, f)
	f.rewriteMine(t, func(doc *MineDoc) {
		one, two := &doc.Candidates[0], &doc.Candidates[1]
		one.Base, one.Head, two.Base, two.Head = two.Base, two.Head, one.Base, one.Head
	})
	f.plant(t, "measured", "0.3")
	requireSpent(t, runReplayOK(t, f.request(t, nil)).Data, 0.6)
}

func rowPath(f *replayFixture, n int) string {
	return filepath.Join(f.repo.dir, ".verdict", "backtest", replayTestRun, "prs", fmt.Sprintf("%03d", n), "replay.json")
}

func rowCosts(data *ReplayData) (costs []any) {
	for i := range data.PRs {
		costs = append(costs, data.PRs[i].Status, optionalFloat(data.PRs[i].CostUSD))
	}
	return costs
}
