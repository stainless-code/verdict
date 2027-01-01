package run

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/spend"
)

// Of the commands that start an agent only run has --consent-over-budget. The
// others say what does work there: which setting to raise, and where.
func TestARefusalOffersOnlyWhatTheCommandHas(t *testing.T) {
	t.Parallel()
	yours := spend.Policy{MonthlyCap: "1", Monthly: &spend.MonthlyLimits{Yours: "1"}}
	its := spend.Policy{MonthlyCap: "1", Monthly: &spend.MonthlyLimits{Repository: "1"}}
	known := spend.Policy{MonthlyCap: "100", Monthly: &spend.MonthlyLimits{Yours: "100"}, RequireKnown: true}
	for name, tc := range map[string]struct {
		policy *spend.Policy
		says   string
		not    []string
		means  core.SpendMeans
	}{
		"run":                 {&yours, "pass run --consent-over-budget for this invocation or raise your own limit, spend.monthly_budget_usd", nil, core.SpendMeans{}},
		"drain":               {&yours, "— raise your own limit, spend.monthly_budget_usd in the operator settings, and fetch again", []string{"consent"}, core.SpendMeans{NoConsent: true}},
		"loop":                {&yours, "— raise your own limit, spend.monthly_budget_usd in the operator settings, and start again", []string{"consent", "fetch"}, core.SpendMeans{NoConsent: true, FetchesItself: true}},
		"loop, repository":    {&its, "defaults.monthly_budget_usd in .verdict/config.json: get the change onto the base branch, then start again", []string{"consent", "fetch"}, core.SpendMeans{NoConsent: true, FetchesItself: true}},
		"replay, repository":  {&its, "keeps the limit of its .verdict/config.json, which cannot be raised any more: start again next month (UTC)", []string{"consent", "fetch", "base branch"}, core.SpendMeans{NoConsent: true, FetchesItself: true, OldCommits: true}},
		"replay":              {&yours, "— raise your own limit, spend.monthly_budget_usd in the operator settings, and start again", []string{"consent", "fetch"}, core.SpendMeans{NoConsent: true, FetchesItself: true, OldCommits: true}},
		"loop, unknown costs": {&known, "spend.require_known_estimate in your settings file — turn it off there and start again", []string{"consent", "fetch"}, core.SpendMeans{NoConsent: true, FetchesItself: true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := monthlyRun(t, tc.policy)
			st.req.SpendMeans = tc.means
			ref := st.authorizeMonthlyCap(t.Context(), spend.Projection{}, *tc.policy)
			if ref == nil || !strings.Contains(ref.Message, tc.says) {
				t.Fatalf("refusal = %v, want %q", ref, tc.says)
			}
			requireNone(t, ref.Message, tc.not)
		})
	}
}

func requireNone(t *testing.T, message string, words []string) {
	t.Helper()
	for _, word := range words {
		if strings.Contains(message, word) {
			t.Errorf("message offers %q: %s", word, message)
		}
	}
}
