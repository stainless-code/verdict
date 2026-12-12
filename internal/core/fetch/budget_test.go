package fetchcore

import (
	"errors"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
)

// TestEstimateRecsWarnsWithSlashPaths pins the user-visible warning to
// forward-slash paths. The sweep globs bundle cost files, and
// [filepath.Glob] returns OS separators, so Windows rendered
// backslashes where the golden and every bundle path uses slashes.
func TestEstimateRecsWarnsWithSlashPaths(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".verdict", "state", "2", "cost.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	var warnings []string
	r := &session{warnings: &warnings}
	if recs := estimateRecs(r, nil); len(recs) != 0 {
		t.Fatalf("recs = %d, want 0", len(recs))
	}
	want := "cost history unreadable — skipped from estimate: .verdict/state/2/cost.json "
	if len(warnings) != 1 || warnings[0] != want {
		t.Fatalf("warnings = %q, want [%q]", warnings, want)
	}
}

func costState(t *testing.T, root, bundle, body string) {
	t.Helper()
	path := filepath.Join(root, ".verdict", "state", bundle, "cost.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func resolvedEffort(tier, layer string) *config.Resolved {
	return &config.Resolved{Defaults: config.ResolvedDefaults{
		Values:  config.EffectiveDefaults{Effort: tier},
		Origins: map[string]config.FieldOrigin{"effort": {Layer: layer, Source: layer}},
	}}
}

func TestCostEstimateHonorsResolvedEffort(t *testing.T) {
	t.Parallel()
	history := `[{"effort":"deep","est_usd":9.00},{"effort":"deep","est_usd":11.00},` +
		`{"effort":"deep","est_usd":10.00},{"effort":"cheap","est_usd":1.00},` +
		`{"effort":"standard","est_usd":5.00}]`
	tests := []struct {
		name    string
		res     *config.Resolved
		records string
		wantT   string
		wantUSD string
	}{
		{"explicit cheap beats deep majority", resolvedEffort("cheap", "repo"), history, "cheap", "1"},
		{"explicit standard overrides history", resolvedEffort("standard", "personal"), history, "standard", "5"},
		{"absent effort keeps the historical pick", resolvedEffort("standard", config.LayerBuiltIn), history, "deep", "10"},
		{"no resolved view keeps the historical pick", nil, history, "deep", "10"},
		{
			"selected tier without records reads unknown", resolvedEffort("deep", "repo"),
			`[{"effort":"cheap","est_usd":1.00}]`, "", "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertEstimate(t, tc.records, tc.res, tc.wantT, tc.wantUSD)
		})
	}
}

func assertEstimate(t *testing.T, records string, res *config.Resolved, wantTier, wantUSD string) {
	t.Helper()
	root := t.TempDir()
	costState(t, root, "2", records)
	r := &session{repoRoot: root, Human: io.Discard, warnings: new([]string)}
	var st budgetState
	if err := costEstimate(r, &st, res); err != nil {
		t.Fatalf("costEstimate: %v", err)
	}
	if st.estTier != wantTier || st.estUSD != wantUSD {
		t.Fatalf("estimate = tier %q usd %q; want tier %q usd %q", st.estTier, st.estUSD, wantTier, wantUSD)
	}
}

func requireKnownNoBudget(t *testing.T) *config.Resolved {
	t.Helper()
	repo, ref := config.Parse([]byte(`{"schema_version":"1","defaults":{}}`))
	if ref != nil {
		t.Fatalf("repo parse: %v", ref)
	}
	resolved, rerr := config.Resolve(&config.Inputs{
		Repo:     repo,
		Personal: &config.PersonalSettings{Spend: config.PersonalSpend{RequireKnownEstimate: true}},
	})
	if rerr != nil {
		t.Fatalf("resolve: %v", rerr)
	}
	return resolved
}

func explicitEffortHistory(t *testing.T, effort, cost string) (*session, *config.Resolved) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Join(".verdict", "state", "1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(".verdict", "state", "1", "cost.json"), []byte(cost), 0o644); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	r := &session{Human: io.Discard, Diag: io.Discard, warnings: &warnings}
	repo, ref := config.Parse([]byte(`{"schema_version":"1","defaults":{"effort":"` + effort + `"}}`))
	if ref != nil {
		t.Fatalf("repo parse: %v", ref)
	}
	resolved, rerr := config.Resolve(&config.Inputs{Repo: repo, Personal: &config.PersonalSettings{}})
	if rerr != nil {
		t.Fatalf("resolve: %v", rerr)
	}
	return r, resolved
}

func TestBudgetGateRequireKnownWithoutBudgetRefuses(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	var warnings []string
	r := &session{Human: io.Discard, Diag: io.Discard, warnings: &warnings}
	resolved := requireKnownNoBudget(t)
	budget := resolveBudget(r, resolved)
	if budget.hasBudget {
		t.Fatalf("fixture armed an ordinary budget: %q from %q", budget.budgetUSD, budget.budgetSrc)
	}
	if err := budgetGate(r, &budget, resolved, false); err == nil {
		t.Fatal("require-known posture with no projection passed without consent")
	} else {
		var ref *core.RefusalError
		if !errors.As(err, &ref) || ref.Code != "budget-unknown" {
			t.Fatalf("strict gate = %v, want budget-unknown", err)
		}
	}
	budget = resolveBudget(r, resolved)
	if err := budgetGate(r, &budget, resolved, true); err != nil {
		t.Fatalf("consented strict gate = %v, want nil", err)
	}
	if !budget.receiptNeeded {
		t.Fatal("a consented blind run with no ceiling armed no receipt")
	}
	assertBlindReceipt(t, r, &budget, dir)
}

func assertBlindReceipt(t *testing.T, r *session, budget *budgetState, dir string) {
	t.Helper()
	if ref := writeBudgetReceipt(t.Context(), r, budget, dir, "2026-01-02T03:04:05Z"); ref != nil {
		t.Fatal(ref)
	}
	raw, rerr := os.ReadFile(filepath.Join(dir, "budget.json"))
	if rerr != nil {
		t.Fatalf("read the consented receipt: %v", rerr)
	}
	body := string(raw)
	if !strings.Contains(body, `"reason": "unknown-estimate"`) {
		t.Errorf("receipt does not state the unknown reason: %s", body)
	}
	if strings.Contains(body, "budget_usd") || strings.Contains(body, "budget_src") {
		t.Errorf("receipt fabricates a ceiling the run never had: %s", body)
	}
}

func TestBudgetGateExplicitEffortEstimatesWithoutCeiling(t *testing.T) {
	r, resolved := explicitEffortHistory(t, "deep",
		`[{"effort":"standard","est_usd":2.00,"models":[]},{"effort":"deep","est_usd":9.00,"models":[]}]`)
	budget := resolveBudget(r, resolved)
	if budget.hasBudget {
		t.Fatal("fixture armed an ordinary budget")
	}
	if err := budgetGate(r, &budget, resolved, false); err != nil {
		t.Fatalf("explicit-effort gate = %v, want nil: a projection is not a guard", err)
	}
	if budget.estTier != "deep" || budget.estUSD != "9" {
		t.Errorf("projection = tier %q $%q, want the deep tier's $9", budget.estTier, budget.estUSD)
	}
	if budget.budgetJSON != nil {
		t.Errorf("a run with no budget reported one: %#v", budget.budgetJSON)
	}
	if budget.receiptNeeded {
		t.Error("a within-projection run with no guard armed a receipt")
	}
}

func TestBudgetGateBuiltinEffortKeepsNoBudgetBehaviour(t *testing.T) {
	t.Chdir(t.TempDir())
	var warnings []string
	r := &session{Human: io.Discard, Diag: io.Discard, warnings: &warnings}
	repo, ref := config.Parse([]byte(`{"schema_version":"1","defaults":{}}`))
	if ref != nil {
		t.Fatalf("repo parse: %v", ref)
	}
	resolved, rerr := config.Resolve(&config.Inputs{Repo: repo, Personal: &config.PersonalSettings{}})
	if rerr != nil {
		t.Fatalf("resolve: %v", rerr)
	}
	budget := resolveBudget(r, resolved)
	if err := budgetGate(r, &budget, resolved, false); err != nil {
		t.Fatalf("plain no-budget gate = %v, want nil", err)
	}
	if budget.estRuns != 0 || budget.estUSD != "" || budget.estTier != "" {
		t.Errorf("a plain run measured history: runs=%d usd=%q tier=%q", budget.estRuns, budget.estUSD, budget.estTier)
	}
}

func TestCostEstimateReadsMeasuredSpendReceipts(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	costState(t, root, "local-claude", `[{"execution_id":"exec-A","est_usd":99}]`)
	ledger := `[{"at":"2026-11-24T10:00:00Z","execution_id":"exec-A","scope":"invocation",` +
		`"invocation_id":"exec-A@1","projected_usd":1.30604299999999994,"priced_by":"measured"},` +
		`{"at":"2026-11-24T11:00:00Z","execution_id":"exec-B","scope":"invocation",` +
		`"invocation_id":"exec-B@1","projected_usd":null}]`
	if err := os.WriteFile(filepath.Join(root, ".verdict", "state", "local-claude", "budget.json"),
		[]byte(ledger), 0o644); err != nil {
		t.Fatal(err)
	}
	var human strings.Builder
	r := &session{repoRoot: root, Human: &human, warnings: new([]string)}
	var st budgetState
	if err := costEstimate(r, &st, nil); err != nil {
		t.Fatalf("costEstimate: %v", err)
	}
	if st.estTier != "standard" || st.estUSD != "1.306" || st.estRuns != 1 || st.estBasis != "measured" {
		t.Fatalf("estimate = tier %q usd %q runs %d basis %q; want standard 1.306 1 measured",
			st.estTier, st.estUSD, st.estRuns, st.estBasis)
	}
	if strings.Contains(human.String(), "no comparable past runs") {
		t.Fatalf("estimate line = %q, want the measured run", human.String())
	}
}

func writeLedger(t *testing.T, root, bundle, body string) {
	t.Helper()
	path := filepath.Join(root, ".verdict", "state", bundle, "budget.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func estimateFor(t *testing.T, root string) budgetState {
	t.Helper()
	r := &session{repoRoot: root, Human: io.Discard, warnings: new([]string)}
	var st budgetState
	if err := costEstimate(r, &st, nil); err != nil {
		t.Fatalf("costEstimate: %v", err)
	}
	return st
}

func invocationRow(inv, at, usd, pricedBy string) string {
	exec, _, _ := strings.Cut(inv, "@")
	row := `{"at":"` + at + `","execution_id":"` + exec + `","scope":"invocation","invocation_id":"` + inv +
		`","projected_usd":` + usd
	if pricedBy != "" {
		row += `,"priced_by":"` + pricedBy + `"`
	}
	return row + "}"
}

func TestCostEstimateCountsAResumedExecutionOnce(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeLedger(t, root, "local-a", "["+
		invocationRow("exec-A@1", "2026-11-24T10:00:00Z", "0.5", "measured")+","+
		invocationRow("exec-A@2", "2026-11-24T11:00:00Z", "0.8", "measured")+"]")
	st := estimateFor(t, root)
	if st.estRuns != 1 || st.estUSD != "1.3" {
		t.Fatalf("estimate = %d run(s) at %q, want 1 run at 1.3", st.estRuns, st.estUSD)
	}
}

func TestCostEstimateKeepsAPartlySettledExecutionUnknown(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeLedger(t, root, "local-a", "["+
		invocationRow("exec-A@1", "2026-11-24T10:00:00Z", "0.5", "measured")+","+
		invocationRow("exec-A@2", "2026-11-24T11:00:00Z", "null", "")+"]")
	st := estimateFor(t, root)
	if st.estUSD != "" || st.estLowerBound == nil || st.estLowerBound.Cmp(big.NewRat(1, 2)) != 0 {
		t.Fatalf("estimate = %q lower bound %v, want unknown with lower bound 0.5", st.estUSD, st.estLowerBound)
	}
}

func TestCostEstimateDropsAnUnidentifiedSelfReportItsReceiptOwns(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	costState(t, root, "local-a", `[{"at":"2026-11-24T12:00:00Z","est_usd":0.01}]`)
	writeLedger(t, root, "local-a", "["+
		invocationRow("exec-A@1", "2026-11-24T10:00:00Z", "1.30604299999999994", "measured")+"]")
	st := estimateFor(t, root)
	if st.estRuns != 1 || st.estUSD != "1.306" {
		t.Fatalf("estimate = %d run(s) at %q, want the 1 measured run at 1.306", st.estRuns, st.estUSD)
	}
}

func TestCostEstimateIgnoresLoopSpawnReceipts(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	costState(t, root, "2", `[{"est_usd":2}]`)
	writeLedger(t, root, "loop-1", `[{"at":"2026-11-24T10:00:00Z","execution_id":"loop-1-review",`+
		`"scope":"spawn","agent":"claude","model":"","projected_usd":7,"priced_by":"measured"}]`)
	st := estimateFor(t, root)
	if st.estRuns != 1 || st.estUSD != "2" {
		t.Fatalf("estimate = %d run(s) at %q, want only the cost.json run at 2", st.estRuns, st.estUSD)
	}
}

func TestNearCapEstimateRefusesExactly(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	costState(t, root, "2", `[{"est_usd":1.00004}]`)
	st := estimateFor(t, root)
	if st.estUSD != "1" {
		t.Fatalf("display estimate = %q, want the rounded 1", st.estUSD)
	}
	st.hasBudget, st.budgetUSD, st.budgetSrc = true, "1", "REVIEW_BUDGET_USD"
	err := gateOrdinaryBudget(&st, false)
	var ref *core.RefusalError
	if !errors.As(err, &ref) || ref.Code != "budget-exceeded" || !strings.Contains(ref.Message, "~$1.0001 exceeds budget $1") {
		t.Fatalf("ordinary guard = %v, want budget-exceeded naming ~$1.0001", err)
	}
	limit := 1.0
	res := &config.Resolved{Spend: config.SpendView{PersonalLimit: &limit}}
	if !errors.As(gatePersonalCeiling(&st, res), &ref) || ref.Code != "spend-capped" ||
		!strings.Contains(ref.Message, "~$1.0001 exceeds the personal spend ceiling $1") {
		t.Fatalf("personal ceiling = %v, want spend-capped naming ~$1.0001", ref)
	}
}

func TestPartlySettledExecutionOwnsItsCostRecord(t *testing.T) {
	t.Parallel()
	for name, record := range map[string]string{
		"named":   `[{"at":"2026-11-24T12:00:00Z","execution_id":"exec-A"}]`,
		"unnamed": `[{"at":"2026-11-24T12:00:00Z"}]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeLedger(t, root, "local-a", "["+
				invocationRow("exec-A@1", "2026-11-24T10:00:00Z", "0.5", "measured")+","+
				invocationRow("exec-A@2", "2026-11-24T11:00:00Z", "null", "")+"]")
			costState(t, root, "local-a", record)
			st := estimateFor(t, root)
			st.hasBudget, st.budgetUSD, st.budgetSrc = true, "0.4", "REVIEW_BUDGET_USD"
			err := gateHistoricalLowerBound(&st, nil, false)
			var ref *core.RefusalError
			if st.estRuns != 1 || !errors.As(err, &ref) || ref.Code != "budget-exceeded" ||
				!strings.Contains(ref.Message, "at least $0.5 ") {
				t.Fatalf("runs %d, gate = %v; want 1 run refused budget-exceeded at least $0.5", st.estRuns, err)
			}
		})
	}
}

func TestLowerBoundComparesExactly(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeLedger(t, root, "local-a", "["+
		invocationRow("exec-A@1", "2026-11-24T10:00:00Z", "0.1", "measured")+","+
		invocationRow("exec-A@2", "2026-11-24T11:00:00Z", "null", "")+"]")
	writeLedger(t, root, "local-b", "["+
		invocationRow("exec-B@1", "2026-11-24T10:00:00Z", "0.2", "measured")+","+
		invocationRow("exec-B@2", "2026-11-24T11:00:00Z", "null", "")+"]")
	st := estimateFor(t, root)
	st.hasBudget, st.budgetUSD, st.budgetSrc = true, "0.15", "REVIEW_BUDGET_USD"
	if err := gateHistoricalLowerBound(&st, nil, false); err != nil {
		t.Fatalf("lower bound exactly at the $0.15 budget = %v, want no refusal", err)
	}
}

func TestBreachPrintsMoneyForALongExactMean(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	costState(t, root, "2", `[{"est_usd":1.00000000000000000000000000000000001}]`)
	st := estimateFor(t, root)
	st.hasBudget, st.budgetUSD, st.budgetSrc = true, "1", "REVIEW_BUDGET_USD"
	err := gateOrdinaryBudget(&st, false)
	var ref *core.RefusalError
	if !errors.As(err, &ref) || !strings.Contains(ref.Message, "~$1.0001 exceeds budget $1") {
		t.Fatalf("ordinary guard = %v, want budget-exceeded naming ~$1.0001", err)
	}
}

func TestMeasuredRunWithoutReadableTimeOwnsItsCostRecord(t *testing.T) {
	t.Parallel()
	for atName, at := range map[string]string{"missing": "", "invalid": `"at":"yesterday",`} {
		for name, record := range map[string]string{
			"named":   `[{"at":"2026-11-24T12:00:00Z","execution_id":"exec-A"}]`,
			"unnamed": `[{"at":"2026-11-24T12:00:00Z"}]`,
		} {
			t.Run(atName+"/"+name, func(t *testing.T) {
				t.Parallel()
				assertUntimedRunOwnsRecord(t, at, record)
			})
		}
	}
}

func assertUntimedRunOwnsRecord(t *testing.T, at, record string) {
	t.Helper()
	root := t.TempDir()
	writeLedger(t, root, "local-a", `[{`+at+`"execution_id":"exec-A","scope":"invocation",`+
		`"invocation_id":"exec-A@1","projected_usd":0.5,"priced_by":"measured"},`+
		invocationRow("exec-A@2", "2026-11-24T13:00:00Z", "null", "")+"]")
	costState(t, root, "local-a", record)
	st := estimateFor(t, root)
	st.hasBudget, st.budgetUSD, st.budgetSrc = true, "0.4", "REVIEW_BUDGET_USD"
	err := gateHistoricalLowerBound(&st, nil, false)
	var ref *core.RefusalError
	if st.estRuns != 1 || !errors.As(err, &ref) || ref.Code != "budget-exceeded" {
		t.Fatalf("runs %d, gate = %v; want 1 run refused budget-exceeded", st.estRuns, err)
	}
}
