package run

import (
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/spend"
)

// monthlyRun is a review in a repository that cost $1.50 this month, beside
// another one that cost $9 on the same computer.
func monthlyRun(t *testing.T, policy *spend.Policy) *state {
	t.Helper()
	root := fixtureRoot(t)
	writeMTDReceipts(t, root, `[{"at":"2026-05-01T12:00:00Z","projected_usd":1.5,"invocation_id":"i1","execution_id":"mtd-1","priced_by":"measured"}]`)
	st := monthlyState(t, root, &scripted{}, false)
	base := t.TempDir()
	st.req.Env["XDG_STATE_HOME"] = base
	if err := spend.AddToMonth(base, "2026-05", []spend.Entry{
		{ID: "invocation:other", At: "2026-05-02T12:00:00Z", Repository: "github.com/acme/site", USD: "9"},
	}); err != nil {
		t.Fatal(err)
	}
	st.req.SpendPolicy = policy
	return st
}

func costing(usd float64) spend.Projection { return spend.Projection{Total: &usd} }

// Your own limit is one for all your repositories, and a repository's holds for
// that one only.
func TestWhoseMonthlyLimitCountsWhat(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		policy spend.Policy
		says   []string
	}{
		"your own": {
			spend.Policy{MonthlyCap: "11", Monthly: &spend.MonthlyLimits{Yours: "11"}},
			[]string{"$10.5", "all your repositories on this computer", "github.com/acme/site $9"},
		},
		"the repository's":          {spend.Policy{MonthlyCap: "11", Monthly: &spend.MonthlyLimits{Repository: "11"}}, nil},
		"the repository's, reached": {spend.Policy{MonthlyCap: "2", Monthly: &spend.MonthlyLimits{Repository: "2"}}, []string{"$1.5", "this repository"}},
		"both, yours first":         {spend.Policy{MonthlyCap: "5", Monthly: &spend.MonthlyLimits{Repository: "5", Yours: "11"}}, []string{"$10.5"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := monthlyRun(t, &tc.policy)
			ref := st.authorizeMonthlyCap(t.Context(), costing(1), tc.policy)
			if tc.says != nil {
				requireRefusal(t, ref, tc.says)
			} else if ref != nil {
				t.Errorf("refused: %v", ref)
			}
		})
	}
}

func TestEarlierRunsAreToldOfOnce(t *testing.T) {
	t.Parallel()
	policy := spend.Policy{MonthlyCap: "100", Monthly: &spend.MonthlyLimits{Yours: "100"}}
	st := monthlyRun(t, &policy)
	for range 2 {
		if ref := st.authorizeMonthlyCap(t.Context(), costing(1), policy); ref != nil {
			t.Fatal(ref)
		}
	}
	if said := strings.Join(st.warnings, "\n"); strings.Count(said, "$1.5 from earlier runs in ") != 1 {
		t.Errorf("warnings = %q, want the earlier spend once", said)
	}
}

// Another repository's limit has to see what this review cost.
func TestAReviewWithoutALimitIsKeptForTheMonth(t *testing.T) {
	t.Parallel()
	req, _, _ := oneReviewer(t, earlyReview, core.Result{Stdout: pricedAnswer("done", "0.25")}, nil)
	base := t.TempDir()
	req.Env["XDG_STATE_HOME"], req.SpendReceipt = base, true
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	entries, err := spend.ReadMonth(base, spend.MonthFor(req.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if total, _ := spend.SumMonth(entries, spend.Asking{}); total.USD != "0.25" || total.Known != 1 {
		t.Errorf("month = %+v, want the one review for $0.25", total)
	}
}

func requireRefusal(t *testing.T, ref *core.RefusalError, says []string) {
	t.Helper()
	if ref == nil || ref.Code != codeSpendCapped {
		t.Fatalf("refusal = %v, want %s", ref, codeSpendCapped)
	}
	for _, want := range says {
		if !strings.Contains(ref.Message, want) {
			t.Errorf("message %q lacks %q", ref.Message, want)
		}
	}
}

// The other run is in another repository, so it sees only the user's file.
func TestARunThatIsAtWorkCountsForTheNext(t *testing.T) {
	t.Parallel()
	policy := spend.Policy{MonthlyCap: "20", Monthly: &spend.MonthlyLimits{Yours: "20"}}
	first := monthlyRun(t, &policy)
	first.req.MaxCostUSD, first.receiptID = "8", "e1@now"
	if ref := first.reserveMonth(t.Context(), &monthHold{id: receiptIDPrefix + first.receiptID, rounds: 1}); ref != nil {
		t.Fatal(ref)
	}
	second := monthlyRun(t, &policy)
	second.req.Env["XDG_STATE_HOME"] = first.req.Env["XDG_STATE_HOME"]
	if ref := second.authorizeMonthlyCap(t.Context(), costing(2), policy); ref == nil || !strings.Contains(ref.Message, "$18.5") ||
		!strings.Contains(ref.Message, "$8 for the review in "+first.req.RepoRootPath()+" that started at 2026-05-15T12:00:00Z, until 2026-05-15T1") {
		t.Errorf("refusal = %v, want one that counts the $8 of the run at work", ref)
	}
	if ref := first.authorizeMonthlyCap(t.Context(), costing(2), policy); ref != nil {
		t.Errorf("a run counts its own reservation: %v", ref)
	}
}

// A killed run has spent part of what was held for it. Only the rest is freed
// when its time is up.
func TestOnlyWhatIsNotSpentYetIsHeld(t *testing.T) {
	t.Parallel()
	policy := spend.Policy{MonthlyCap: "10", Monthly: &spend.MonthlyLimits{Yours: "10"}}
	st := monthlyRun(t, &policy)
	if err := spend.AddToMonth(st.req.Env["XDG_STATE_HOME"], "2026-05", []spend.Entry{{
		ID: "invocation:killed", At: "2026-05-15T11:59:00Z", Repository: "github.com/acme/app",
		AtLeast: "0.7", Reserved: "0.8", Until: "2026-05-15T12:20:00Z",
	}}); err != nil {
		t.Fatal(err)
	}
	ref := st.authorizeMonthlyCap(t.Context(), spend.Projection{}, policy)
	requireRefusal(t, ref, []string{
		"month-to-date $11.3 exceeds it alone, and what this review will cost is not known yet",
		"only held, for reviews at work or killed: $0.1 for the review in github.com/acme/app",
	})
}

// A run belongs to the month in which it started, as its receipt does.
func TestARunOverTheTurnOfTheMonthStaysInItsMonth(t *testing.T) {
	t.Parallel()
	req, cmdr, _ := oneReviewer(t, earlyReview, core.Result{Stdout: pricedAnswer("done", "0.25")}, nil)
	base := t.TempDir()
	req.Env["XDG_STATE_HOME"], req.SpendReceipt = base, true
	var ended atomic.Bool
	req.Now = func() time.Time {
		if ended.Load() {
			return time.Date(2026, 6, 1, 0, 0, 1, 0, time.UTC)
		}
		return time.Date(2026, 5, 31, 23, 59, 59, 0, time.UTC)
	}
	write := cmdr.write
	cmdr.write = func() { write(); ended.Store(true) }
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	may, june := monthAt(t, base, time.Date(2026, 5, 31, 0, 0, 0, 0, time.UTC)), monthAt(t, base, req.Now())
	if may.USD != "0.25" || may.Known != 1 || june.Known+june.Unknown != 0 {
		t.Errorf("May = %+v, June = %+v, want the $0.25 in May alone", may, june)
	}
}

// The loop admits and prices each agent it starts by itself.
func TestALoopsAgentIsKeptForTheMonth(t *testing.T) {
	t.Parallel()
	st := monthlyRun(t, &spend.Policy{MonthlyCap: "100"})
	st.req.MaxCostUSD = "3"
	dir, base := bundleDir(st.req.RepoRoot), st.req.Env["XDG_STATE_HOME"]

	if _, ref := AuthorizeSpawn(t.Context(), st.req, dir, "launch-1", ""); ref != nil {
		t.Fatal(ref)
	}
	if got := monthAt(t, base, st.now()); got.USD != "13.5" || got.Unknown != 1 {
		t.Errorf("while it works: %+v, want $9, $1.50 from before and the $3 it may cost", got)
	}
	if _, ref := PriceSpawn(t.Context(), st.req, dir, "launch-1", "0.5", spend.PricedMeasured); ref != nil {
		t.Fatal(ref)
	}
	if got := monthAt(t, base, st.now()); got.USD != "11" || got.Unknown != 0 {
		t.Errorf("after it: %+v, want $9, $1.50 from before and $0.50", got)
	}
}

// Nobody can say what it cost, but it is over: the next loop must not wait for
// what was held for it.
func TestALoopsAgentWithoutAPriceLetsGo(t *testing.T) {
	t.Parallel()
	st := monthlyRun(t, &spend.Policy{MonthlyCap: "100"})
	st.req.MaxCostUSD = "3"
	dir, base := bundleDir(st.req.RepoRoot), st.req.Env["XDG_STATE_HOME"]
	if _, ref := AuthorizeSpawn(t.Context(), st.req, dir, "launch-1", ""); ref != nil {
		t.Fatal(ref)
	}
	if warnings := EndSpawn(t.Context(), st.req, dir, "launch-1"); len(warnings) > 0 {
		t.Errorf("warnings = %q", warnings)
	}
	if got := monthAt(t, base, st.now()); got.USD != "10.5" || got.Unknown != 1 || len(got.Held) != 0 {
		t.Errorf("month = %+v, want $9, $1.50 and one agent of unknown cost, nothing held", got)
	}
}

func TestALoopsAgentStaysInTheMonthItStartedIn(t *testing.T) {
	t.Parallel()
	st := monthlyRun(t, &spend.Policy{MonthlyCap: "100"})
	st.req.MaxCostUSD = "3"
	may, june := time.Date(2026, 5, 31, 23, 59, 59, 0, time.UTC), time.Date(2026, 6, 1, 0, 0, 1, 0, time.UTC)
	dir, base := bundleDir(st.req.RepoRoot), st.req.Env["XDG_STATE_HOME"]
	st.req.Now = func() time.Time { return may }
	if _, ref := AuthorizeSpawn(t.Context(), st.req, dir, "launch-1", ""); ref != nil {
		t.Fatal(ref)
	}
	st.req.Now = func() time.Time { return june }
	if _, ref := PriceSpawn(t.Context(), st.req, dir, "launch-1", "0.5", spend.PricedMeasured); ref != nil {
		t.Fatal(ref)
	}
	if got := monthAt(t, base, may); got.USD != "11" || got.Unknown != 0 || len(got.Held) != 0 {
		t.Errorf("May = %+v, want $9, $1.50 and the $0.50 of the agent, nothing held", got)
	}
}

func monthAt(t *testing.T, base string, now time.Time) *spend.RepositorySum {
	t.Helper()
	entries, err := spend.ReadMonth(base, spend.MonthFor(now))
	if err != nil {
		t.Fatal(err)
	}
	total, _ := spend.SumMonth(entries, spend.Asking{At: now})
	return &total
}

// A run that is killed has no end to write its cost at, so what an agent said
// is written before the next one starts.
func TestAnAgentsCostIsKeptBeforeTheRunEnds(t *testing.T) {
	t.Parallel()
	req, cmdr, dir := oneReviewer(t, "", core.Result{Stdout: pricedAnswer("done", "0.25")}, nil)
	base := t.TempDir()
	req.Env["XDG_STATE_HOME"], req.SpendReceipt = base, true
	cmdr.write = func() {
		if cmdr.calls < 2 {
			return
		}
		writeUnder(t, dir, reviewFile, earlyReview)
		requireAtLeast(t, "the month", monthAt(t, base, req.Now()).MTD(""))
		requireAtLeast(t, "the bundle", spend.AggregateMTD(filepath.Dir(dir), req.Now()))
	}
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	if got := monthAt(t, base, req.Now()); cmdr.calls != 2 || got.USD != "0.5" || got.Unknown != 0 {
		t.Errorf("after %d launches: %+v, want the one run for $0.50", cmdr.calls, got)
	}
	if raw := string(readFile(t, filepath.Join(dir, spend.LedgerFile))); strings.Contains(raw, spend.FieldMeasuredAtLeast) {
		t.Errorf("a settled receipt still says at least: %s", raw)
	}
}

func requireAtLeast(t *testing.T, where string, got spend.MTD) {
	t.Helper()
	if got.KnownUSD != "0.25" || got.UnknownCount != 1 {
		t.Errorf("%s while the second agent works: %+v, want at least $0.25", where, got)
	}
}
