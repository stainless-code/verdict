package run

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
)

const goodLine = `{"id":"invocation:x","at":"2026-05-02T12:00:00Z","repository":"github.com/acme/site","usd":2}` + "\n"

// damagedMonths are the ways in which the user's file for the month can be of
// no use, each with what the message says to do about it.
var damagedMonths = map[string]struct {
	damage func(t *testing.T, base, file string)
	says   []string
}{
	"a line that is no receipt": {
		func(t *testing.T, _, file string) { t.Helper(); writeMonthFile(t, file, goodLine+"not a receipt\n") },
		[]string{"line 2", "delete that line"},
	},
	"a line that is cut off": {
		func(t *testing.T, _, file string) { t.Helper(); writeMonthFile(t, file, goodLine+goodLine[:40]) },
		[]string{"line 2", "delete that line"},
	},
	"a folder that cannot be written": {
		func(t *testing.T, _, file string) {
			t.Helper()
			writeMonthFile(t, file, goodLine)
			writeProtect(t, filepath.Dir(file))
		},
		[]string{"cannot be written", "make its folder writable"},
	},
	"a state home that cannot be written": {
		func(t *testing.T, base, _ string) { t.Helper(); writeProtect(t, base) },
		[]string{"cannot be written", "make its folder writable"},
	},
}

func writeMonthFile(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeProtect(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a folder without write permission can be written here")
	}
	const readOnly, writable = 0o500, 0o700
	if err := os.Chmod(dir, readOnly); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, writable) }) //nolint:errcheck // the folder is thrown away
}

// starts are the two ways in which a launch is let through: of a run, and of a
// loop, which writes down each agent it starts.
var starts = map[string]func(t *testing.T, st *state) *core.RefusalError{
	"run": func(t *testing.T, st *state) *core.RefusalError {
		t.Helper()
		captured := &config.RunState{Execution: &core.ExecutionReference{ID: "e1"}}
		return st.authorizeProjection(t.Context(), spawnBundle(t, st.req.RepoRoot), captured, 1, []spend.Phase{}, costing(1))
	},
	"loop": func(t *testing.T, st *state) *core.RefusalError {
		t.Helper()
		dir := spawnBundle(t, st.req.RepoRoot)
		id := "launch-" + receiptNonce()
		warnings, ref := AuthorizeSpawn(t.Context(), st.req, dir, id, "")
		if ref != nil {
			return ref
		}
		st.warnings = append(st.warnings, warnings...)
		warnings, ref = PriceSpawn(t.Context(), st.req, dir, id, "0.5", spend.PricedMeasured)
		st.warnings = append(st.warnings, warnings...)
		return ref
	},
}

func damagedRun(t *testing.T, damage func(t *testing.T, base, file string), policy *spend.Policy) *state {
	t.Helper()
	st := monthlyState(t, fixtureRoot(t), &scripted{}, false)
	base := t.TempDir()
	st.req.Env["XDG_STATE_HOME"], st.req.SpendPolicy = base, policy
	damage(t, base, spend.MonthFile(base, "2026-05"))
	return st
}

// withDamage runs check for each damaged month and each way to start.
func withDamage(t *testing.T, policy *spend.Policy, check func(t *testing.T, st *state, ref *core.RefusalError, says []string)) {
	t.Helper()
	for name, tc := range damagedMonths {
		for how, start := range starts {
			t.Run(how+", "+name, func(t *testing.T) {
				t.Parallel()
				st := damagedRun(t, tc.damage, policy)
				check(t, st, start(t, st), tc.says)
			})
		}
	}
}

// Nobody who set no limit may lose a review over the file that adds it up.
func TestWithoutALimitTheMonthNeverStopsAnything(t *testing.T) {
	t.Parallel()
	withDamage(t, &spend.Policy{}, func(t *testing.T, _ *state, ref *core.RefusalError, _ []string) {
		t.Helper()
		if ref != nil {
			t.Errorf("refused: %v", ref)
		}
	})
}

func TestWithALimitADamagedMonthSaysWhatToDo(t *testing.T) {
	t.Parallel()
	limit := &spend.Policy{MonthlyCap: "100", Monthly: &spend.MonthlyLimits{Yours: "100"}}
	withDamage(t, limit, func(t *testing.T, st *state, ref *core.RefusalError, says []string) {
		t.Helper()
		requireUnreadable(t, ref, append(slices.Clone(says), filepath.ToSlash(st.req.Env["XDG_STATE_HOME"])))
		// A receipt of a run that never began would count as one of unknown cost.
		if rows := receipts(t, st); rows != 0 {
			t.Errorf("%d receipts, want none", rows)
		}
	})
}

func requireUnreadable(t *testing.T, ref *core.RefusalError, says []string) {
	t.Helper()
	if ref == nil || ref.Code != readcommon.CodeSpendUnreadable {
		t.Fatalf("refusal = %v, want %s", ref, readcommon.CodeSpendUnreadable)
	}
	for _, want := range says {
		if !strings.Contains(ref.Message, want) {
			t.Errorf("message %q lacks %q", ref.Message, want)
		}
	}
}

func receipts(t *testing.T, st *state) int {
	t.Helper()
	rows, err := spend.ReadLedger(spawnBundle(t, st.req.RepoRoot))
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

// The limit was checked, and only then the disk is full or the folder locked.
func TestARunThatCannotBeHeldLeavesNoReceipt(t *testing.T) {
	t.Parallel()
	for how, start := range starts {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			startTwice(t, start)
		})
	}
}

func startTwice(t *testing.T, start func(t *testing.T, st *state) *core.RefusalError) {
	t.Helper()
	st := damagedRun(t, func(*testing.T, string, string) {}, &spend.Policy{MonthlyCap: "100"})
	st.req.MaxCostUSD = "3"
	if ref := start(t, st); ref != nil {
		t.Fatal(ref)
	}
	writeProtect(t, filepath.Dir(spend.MonthFile(st.req.Env["XDG_STATE_HOME"], "2026-05")))
	before := receipts(t, st)
	requireUnreadable(t, start(t, st), nil)
	if after := receipts(t, st); after != before {
		t.Errorf("%d receipts, want the %d from before", after, before)
	}
}

// Another run works on the sums for longer than anyone waits.
func TestABusyMonthSaysWhichLockIsHeld(t *testing.T) {
	t.Parallel()
	st := damagedRun(t, func(*testing.T, string, string) {}, &spend.Policy{MonthlyCap: "100"})
	unlock, err := st.acquireMonthlyLock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	requireUnreadable(t, starts["run"](t, st), []string{"is in use by another run", "wait for it", "month.lock"})
}

// A whole review ends as it would have, and says once that its cost is missing
// from the sum.
func TestAReviewWithoutALimitSaysOnceWhatIsMissing(t *testing.T) {
	t.Parallel()
	for name, tc := range damagedMonths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reviewOverDamage(t, tc.damage)
		})
	}
}

func reviewOverDamage(t *testing.T, damage func(t *testing.T, base, file string)) {
	t.Helper()
	req, _, _ := oneReviewer(t, earlyReview, core.Result{Stdout: pricedAnswer("done", "0.25")}, nil)
	base := t.TempDir()
	req.Env["XDG_STATE_HOME"], req.SpendReceipt = base, true
	damage(t, base, spend.MonthFile(base, spend.MonthFor(req.Now())))
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	told := slices.DeleteFunc(slices.Clone(resp.Warnings), func(w string) bool { return !strings.Contains(w, "sum of the month") })
	if len(told) != 1 || !strings.Contains(told[0], filepath.ToSlash(base)) || strings.Contains(told[0], "re-run") {
		t.Errorf("warnings = %q, want one that names the file and asks for no second review", resp.Warnings)
	}
}
