package run

import (
	"os"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/spend"
)

// Nobody who set no limit is worse off for the receipt: a ledger that cannot
// take one stops nothing, and an unknown cost is not worth a word.
func TestWithoutALimitTheReceiptAsksNothing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		policy *spend.Policy
		want   string
	}{
		"no limit": {policy: &spend.Policy{}}, "no settings at all": {},
		"a monthly limit": {policy: &spend.Policy{MonthlyCap: "5"}, want: "spend-unreadable"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ref, said := besideADamagedLedger(t, tc.policy)
			if code := codeOf(ref); code != tc.want || tc.want == "" && strings.Contains(said, "spend") {
				t.Errorf("refusal = %v, want %q; warnings:\n%s", ref, tc.want, said)
			}
		})
	}
}

// besideADamagedLedger is a run in a bundle whose budget.json is no JSON.
func besideADamagedLedger(t *testing.T, policy *spend.Policy) (ref *core.RefusalError, said string) {
	t.Helper()
	const damaged = "{not json"
	req, _, dir := oneFinder(t, policy, "", claudeResult(t, fenced(salvagedFinding), "0.25"))
	if err := os.WriteFile(dir+"/budget.json", []byte(damaged), 0o600); err != nil {
		t.Fatal(err)
	}
	warned := &collector{}
	req.Progress = warned
	_, ref = Run(t.Context(), req)
	if raw := string(readFile(t, dir+"/budget.json")); raw != damaged {
		t.Errorf("the damaged ledger became %q", raw)
	}
	return ref, strings.Join(warned.warns, "\n")
}

func TestAnUnknownPriceMattersOnlyToALimit(t *testing.T) {
	t.Parallel()
	const tokens = `{"type":"item.completed","item":{"type":"agent_message","text":"x"}}` + "\n" +
		`{"type":"turn.completed","usage":{"input_tokens":10,"cached_input_tokens":0,"output_tokens":5}}`
	for limit, warned := range map[string]bool{"": false, "5": true} {
		req, _, _ := oneFinder(t, &spend.Policy{MonthlyCap: limit}, "", tokens)
		req.Agent, req.AllowAgentShell = "codex", true
		said := &collector{}
		req.Progress = said
		_, _ = Run(t.Context(), req) //nolint:errcheck // the warnings are what is under test
		if got := strings.Contains(strings.Join(said.warns, "\n"), "spend is unpriced"); got != warned {
			t.Errorf("limit %q: warnings = %q, want one about the price: %v", limit, said.warns, warned)
		}
	}
}

func codeOf(ref *core.RefusalError) string {
	if ref == nil {
		return ""
	}
	return ref.Code
}

// An agent that was paid for a failing answer is not started a second time
// because the answer speaks of the option.
func TestAnAnswerAboutTheOptionIsNoRefusalOfIt(t *testing.T) {
	t.Parallel()
	req, cmdr, dir := oneFinder(t, &spend.Policy{MonthlyCap: "5"}, "", claudeResult(t, "The script said: unknown option '--output-format'.", "0.25"))
	cmdr.res.ExitCode = 1
	_, ref := Run(t.Context(), req)
	if ref == nil || cmdr.calls != 1 {
		t.Errorf("refusal = %v after %d launches, want one launch", ref, cmdr.calls)
	}
	if total := spend.BundleTotal(dir); total.KnownUSD != "0.25" || total.UnknownCount != 0 {
		t.Errorf("bundle spend = %+v, want the launch counted", total)
	}
}
