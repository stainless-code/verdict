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

// A replayed review starts at a commit of the past and keeps the limit that the
// repository had there, whatever the base branch says now.
func TestReplayKeepsTheRepositorysLimitOfItsBase(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	limit := func(usd string) string {
		f.repo.write(".verdict/config.json", `{"schema_version":"1","defaults":{"monthly_budget_usd":`+usd+`}}`)
		f.repo.git("add", "-f", ".verdict/config.json")
		f.repo.git("commit", "-qm", "limit "+usd)
		return f.repo.head()
	}
	base := limit("0.5")
	f.repo.write("a.txt", "another one\n")
	f.repo.git("commit", "-qam", "a change")
	head := f.repo.head()
	limit("100")
	f.rewriteMine(t, func(doc *MineDoc) {
		for i := range doc.Candidates {
			doc.Candidates[i].Base, doc.Candidates[i].Head = base, head
		}
	})
	f.plant(t, "measured", "0.6")
	_, ref := RunReplay(t.Context(), f.request(t, func(r *ReplayRequest) { r.Runtime.Env["XDG_STATE_HOME"] = t.TempDir() }))
	if ref == nil || ref.Code != "spend-capped" || f.launches(t) != 1 {
		t.Fatalf("refusal = %v after %d launches, want spend-capped after the first", ref, f.launches(t))
	}
	if !strings.Contains(ref.Message, "start again next month (UTC)") || strings.Contains(ref.Message, "base branch") {
		t.Errorf("message = %q, want what still helps", ref.Message)
	}
}
