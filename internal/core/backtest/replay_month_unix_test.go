//go:build unix

package backtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/spend"
)

// A replay is as paid for as any review, and stops at the same limit.
func TestReplayStopsAtYourMonthlyLimit(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	home := t.TempDir()

	settings := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(settings, []byte(`{"spend":{"monthly_budget_usd":0.5}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f.plant(t, "write", "0.6")
	req := f.request(t, func(r *ReplayRequest) {
		r.SettingsPath, r.Runtime.Env["XDG_STATE_HOME"] = settings, home
		r.Runtime.Now = time.Now // the agent's own cost record is as old as its file
	})
	_, ref := RunReplay(t.Context(), req)
	if ref == nil || ref.Code != "spend-capped" || !strings.Contains(ref.Message, "$0.6") || f.launches(t) != 1 {
		t.Errorf("refusal = %v after %d launches, want spend-capped after the first for $0.60", ref, f.launches(t))
	}
	entries, err := spend.ReadMonth(home, spend.MonthFor(req.Runtime.Now()))
	if total, _ := spend.SumMonth(entries, spend.Asking{}); err != nil || total.USD != "0.6" {
		t.Errorf("month = %+v, %v, want the $0.60 of the one review", total, err)
	}
}
