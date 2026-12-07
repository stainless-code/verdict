package run

import (
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/config"
)

// TestPricesOnlySettingsKeepTheCapturedGuard proves a settings file that only
// prices models yields no policy at all: an empty policy would replace the
// captured personal limit and known-estimate guard a resume was admitted
// under, so a price would widen what the run may spend.
func TestPricesOnlySettingsKeepTheCapturedGuard(t *testing.T) {
	t.Parallel()
	priced := config.PersonalSpend{Prices: map[string]agentcatalog.PriceOverride{
		"gpt-5": {InputUSD: "1.25", CachedInputUSD: "0.125", OutputUSD: "10"},
	}}
	if got := personalPolicy(priced); got != nil {
		t.Fatalf("personalPolicy(prices only) = %+v, want nil", got)
	}
	limit := 5.0
	got := personalPolicy(config.PersonalSpend{BudgetUSD: &limit, Prices: priced.Prices})
	if got == nil || got.Personal != "5" {
		t.Fatalf("personalPolicy(with a limit) = %+v, want the personal 5", got)
	}
	strict := config.PersonalSpend{RequireKnownEstimate: true, Prices: priced.Prices}
	if got := personalPolicy(strict); got == nil || !got.RequireKnown {
		t.Fatalf("personalPolicy(require_known_estimate) = %+v, want the guard kept", got)
	}
}
