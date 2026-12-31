package run

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
)

// oneFinder is a `verdict run --finders 1` whose agent prints out.
func oneFinder(t *testing.T, policy *spend.Policy, spentUSD, out string) (*core.RunRequest, *scripted, string) {
	t.Helper()
	root := fixtureRoot(t)
	if spentUSD != "" {
		writeOneMTD(t, readcommon.StateDir(root)+"/7",
			`[{"at":"`+core.NowUTC(request(root, nil).Now())+`","execution_id":"earlier","projected_usd":`+spentUSD+`}]`)
	}
	cmdr := &scripted{res: core.Result{Stdout: out}}
	req := request(root, cmdr)
	req.SpendReceipt, req.SpendPolicy = true, policy
	return req, cmdr, bundleDir(root)
}

func TestOneFinderIsHeldToTheSpendLimits(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		spent  string
		want   string
		policy spend.Policy
	}{
		"month over":             {policy: spend.Policy{MonthlyCap: "1"}, spent: "1.5", want: "spend-capped"},
		"known estimate, capped": {policy: spend.Policy{MonthlyCap: "9", RequireKnown: true}, want: "budget-unknown"},
		"known estimate alone":   {policy: spend.Policy{RequireKnown: true}, want: "budget-unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req, cmdr, _ := oneFinder(t, &tc.policy, tc.spent, fenced(salvagedFinding))
			if _, ref := Run(t.Context(), req); ref == nil || ref.Code != tc.want || cmdr.calls != 0 {
				t.Errorf("refusal = %v after %d launches, want %s before the first", ref, cmdr.calls, tc.want)
			}
		})
	}
}

func TestOneFinderRecordsWhatItCost(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		monthly string
		consent bool
	}{
		"no limit": {}, "under the limit": {monthly: "2"}, "over it, with consent": {monthly: "1", consent: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req, _, dir := oneFinder(t, &spend.Policy{MonthlyCap: tc.monthly}, "1.5", claudeResult(t, fenced(salvagedFinding), "0.25"))
			req.ConsentOverBudget = tc.consent
			_, ref := Run(t.Context(), req)
			if total := spend.BundleTotal(dir); ref != nil || total.KnownUSD != "0.25" || total.UnknownCount != 0 {
				t.Errorf("refusal %v, bundle spend %+v; want one receipt of 0.25", ref, total)
			}
		})
	}
}

func TestARunWithoutTheReceiptRecordsNone(t *testing.T) {
	t.Parallel()
	req, cmdr, dir := oneFinder(t, &spend.Policy{MonthlyCap: "1"}, "1.5", fenced(salvagedFinding))
	req.SpendReceipt = false
	if _, ref := Run(t.Context(), req); ref != nil || cmdr.calls != 1 {
		t.Fatalf("refusal = %v after %d launches; a caller that admits its own launches is not held here", ref, cmdr.calls)
	}
	if ledger, err := spend.ReadLedger(dir); err != nil || ledger != nil {
		t.Errorf("ledger = %v, %v; want none", ledger, err)
	}
}

func TestALimitSaysBeforehandThatItWillNotSeeTheRun(t *testing.T) {
	t.Parallel()
	const line = "this run will not count toward your monthly limit of $5: "
	for name, tc := range map[string]struct {
		agent   string
		limit   string
		message string
		pass    []string
	}{
		"an agent that reports none": {agent: "cursor", limit: "5", message: line + "cursor reports neither its cost"},
		"its own output format": {
			agent: "claude", limit: "5", pass: []string{"--output-format", "text"}, message: line + "your `--` arguments choose",
		},
		"an agent that reports it": {agent: "claude", limit: "5"},
		"no limit":                 {agent: "cursor"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req, cmdr, _ := oneFinder(t, &spend.Policy{MonthlyCap: tc.limit}, "", fenced(salvagedFinding))
			req.Agent, req.PassThrough, req.AllowAgentShell, req.AllowAgentTooling = tc.agent, tc.pass, true, true
			got := uncountedBefore(t, req, cmdr)
			if !strings.HasPrefix(got, tc.message) || (got == "") != (tc.message == "") {
				t.Errorf("before the launch it said %q, want %q", got, tc.message)
			}
		})
	}
}

// uncountedBefore is what the run said about its limit until its agent started.
func uncountedBefore(t *testing.T, req *core.RunRequest, cmdr *scripted) string {
	t.Helper()
	said, before := &collector{}, []string{"it never launched, so nothing could count toward it"}
	req.Progress = said
	cmdr.write = func() { before = slices.Clone(said.warns) }
	_, _ = Run(t.Context(), req) //nolint:errcheck // the warning is what is under test
	return strings.Join(slices.DeleteFunc(before, func(l string) bool { return !strings.Contains(l, "count toward") }), "\n")
}

func TestAFailedAgentIsQuotedInItsOwnWords(t *testing.T) {
	t.Parallel()
	req, cmdr, dir := oneFinder(t, nil, "", claudeResult(t, "I could not read the diff.\nIt was empty.", "0.25"))
	cmdr.res.ExitCode = 3
	_, ref := Run(t.Context(), req)
	if ref == nil || !strings.Contains(ref.Message, "agent: I could not read the diff.\n  agent: It was empty.") ||
		strings.Contains(ref.Message, "total_cost_usd") {
		t.Errorf("refusal = %v, want the agent's text without the JSON around it", ref)
	}
	if tail := string(readFile(t, dir+"/launcher.json")); strings.Contains(tail, "total_cost_usd") || !strings.Contains(tail, "It was empty.") {
		t.Errorf("launcher.json records:\n%s\nwant the agent's text as its output_tail", tail)
	}
	if total := spend.BundleTotal(dir); total.KnownUSD != "0.25" {
		t.Errorf("bundle spend = %+v, want the failed launch counted", total)
	}
}

// TestAPartlyKnownRunKeepsItsKnownPart prices one launch of two: the run's
// receipt says at least that much, and that its whole cost is unknown.
func TestAPartlyKnownRunKeepsItsKnownPart(t *testing.T) {
	t.Parallel()
	req, _, dir := oneFinder(t, nil, "", "")
	st := &state{req: req, meter: &meter{}}
	if ref := st.authorizeSpend(t.Context(), dir, 2); ref != nil {
		t.Fatal(ref)
	}
	st.meter.add(measured("0.06", spend.PricedMeasured))
	st.meter.miss()
	st.settleExecution(t.Context(), dir)
	total := spend.BundleTotal(dir)
	if total.KnownUSD != "0.06" || total.UnknownCount != 1 {
		t.Errorf("bundle spend = %+v, want 0.06 known and one unknown", total)
	}
	if got := spend.MeasuredSpend(dir); got != (spend.Measured{USD: "0.06", Rows: 1, Partial: 1}) {
		t.Errorf("measured = %+v, want 0.06 from one partial receipt", got)
	}
}

// halfPriced is a pair of finders of which the first says what it cost. The
// second ends without a word, once the first had time to write a receipt.
type halfPriced struct {
	*phaseCommander
	stdout string
}

// priced looks while run replaces the file, which Windows refuses for a moment.
func (h *halfPriced) priced() bool {
	raw, err := atomic.ReadFileRetry(h.dir + "/budget.json")
	if err != nil {
		h.t.Error(err)
	}
	return strings.Contains(string(raw), "priced_by")
}

func (h *halfPriced) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	phase, _ := phaseOf(cmd)
	if phase == "x-finder-2" {
		deadline := time.Now().Add(300 * time.Millisecond)
		for time.Now().Before(deadline) && !h.priced() {
			time.Sleep(5 * time.Millisecond)
		}
		return core.Result{ExitCode: 7}, nil
	}
	res, err := h.phaseCommander.Run(ctx, cmd)
	if phase == "x-finder-1" {
		res.Stdout = h.stdout
	}
	return res, err
}

// TestOnlyTheWholeRunSettlesItsReceipt has one finder end before the other: a
// receipt settled by then would call the run's cost known.
func TestOnlyTheWholeRunSettlesItsReceipt(t *testing.T) {
	t.Parallel()
	req, inner := coordinatorFixture(t)
	req.Commander = &halfPriced{phaseCommander: inner, stdout: claudeResult(t, "done", "0.02")}
	if _, ref := TwoFinders(t.Context(), req); ref == nil {
		t.Fatal("a run whose second finder failed succeeded")
	}
	if total := spend.BundleTotal(inner.dir); total.KnownUSD != "0.02" || total.UnknownCount != 1 {
		t.Errorf("bundle spend = %+v, want 0.02 known and the run's cost unknown", total)
	}
}

// TestACutStderrShowsNoPartOfASecret keeps the end of a long stderr that
// begins in the middle of a secret, and shrinks so far when it is redacted
// that its start is shown too.
func TestACutStderrShowsNoPartOfASecret(t *testing.T) {
	t.Parallel()
	secret := strings.Repeat("k3y-", 1000) + "\nk3y<\"3nd"
	quoted := strings.NewReplacer("\n", `\n`, `"`, `\"`).Replace(secret)
	long := strings.Repeat("retrying, ", 900)
	readable := regexp.MustCompile("k3y|3nd|dXNl")
	for name, text := range map[string]string{
		"its first line":        secret[2001:] + "\n" + strings.Repeat(secret+"\n", 20) + "the reason",
		"its last line":         secret[len(secret)-4:] + "\nthe reason",
		"written as JSON":       quoted[2001:] + "\", more\n" + "the reason",
		"one long line":         secret[4001:] + long + "the reason",
		"a header of its own":   "c dXNlcjprM3ktazN5LQ==\nthe reason",
		"no secret, one line":   long + "the reason",
		"one line that ends":    long + "the reason\n",
		"one line, and an exit": long + "the reason\nexit 1\n",
		"no secret, many lines": "half a line\n" + long + "\nthe reason",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if shown := failedWithCutStderr(t, text, secret); readable.MatchString(shown) {
				t.Errorf("a part of the secret is readable: %.300s", shown)
			}
		})
	}
}

func failedWithCutStderr(t *testing.T, stderr, secret string) (shown string) {
	t.Helper()
	req, cmdr, dir := oneFinder(t, nil, "", claudeResult(t, "I could not continue.", "0.25"))
	req.Environ = append(req.Environ, "SERVICE_PASSWORD="+secret)
	cmdr.res.ExitCode, cmdr.res.StderrTailCut, cmdr.res.StderrTail = 3, true, stderr
	_, ref := Run(t.Context(), req)
	if ref == nil || !strings.Contains(ref.Message, "the reason") {
		t.Fatalf("refusal = %v, want the end of stderr", ref)
	}
	return ref.Message + string(readFile(t, dir+"/launcher.json"))
}

// TestARefusalForAnUnknownCostNamesTheLimitToo answers a consent that lifts
// both limits.
func TestARefusalForAnUnknownCostNamesTheLimitToo(t *testing.T) {
	t.Parallel()
	for spent, over := range map[string]bool{"0.5": false, "1.5": true} {
		req, _, _ := oneFinder(t, &spend.Policy{MonthlyCap: "1", RequireKnown: true}, spent, "")
		_, ref := Run(t.Context(), req)
		if ref == nil || ref.Code != "budget-unknown" ||
			strings.Contains(ref.Message, "monthly spend ceiling $1 exceeded in this checkout — month-to-date $1.5") != over {
			t.Errorf("spent %s: refusal = %v, want budget-unknown, naming the ceiling: %v", spent, ref, over)
		}
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
