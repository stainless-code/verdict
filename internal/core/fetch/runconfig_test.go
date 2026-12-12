package fetchcore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
)

func baseLsTree(base, body string) string {
	return "100644 blob " + base + " " + itoa(len(body)) + "\t.verdict/config.json\x00"
}

func TestResolvePhaseTwoPrefersBaseOverWorktree(t *testing.T) {
	rc, base := resolveOverDirtyWorktree(t)
	assertBasePolicyWins(t, rc, base)
}

func resolveOverDirtyWorktree(t *testing.T) (*runConfig, string) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	base := `{"schema_version":"1","defaults":{"panel":["base-panel"],"budget_usd":9.5}}`
	head := `{"schema_version":"1","defaults":{"panel":["head-panel"],"budget_usd":1.5}}`
	if err := os.MkdirAll(".verdict", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".verdict/config.json", []byte(head), 0o644); err != nil {
		t.Fatal(err)
	}
	const baseSHA = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		"git\x00ls-tree\x00-lz\x00" + baseSHA + "\x00--\x00.verdict/config.json": {stdout: baseLsTree(baseSHA, base)},
		"git\x00show\x00" + baseSHA + ":.verdict/config.json":                    {stdout: base},
	}}
	rc, ref := resolvePhaseOne(map[string]string{}, "", false)
	if ref != nil {
		t.Fatalf("phase one: %v", ref)
	}
	if rerr := rc.resolvePhaseTwo(context.Background(), cmdr, "o/r", baseSHA, false, nil, ""); rerr != nil {
		t.Fatalf("phase two: %v", rerr)
	}
	return rc, base
}

func assertBasePolicyWins(t *testing.T, rc *runConfig, base string) {
	t.Helper()
	if got := rc.resolved.Defaults.Values.Panel; len(got) != 1 || got[0] != "base-panel" {
		t.Fatalf("panel = %v, want [base-panel] from the base commit", got)
	}
	if got := rc.resolved.Defaults.Values.BudgetUSD; got == nil || *got != 9.5 {
		t.Fatalf("budget = %v, want 9.5 from the base commit", got)
	}
	if string(rc.raw) != base {
		t.Fatalf("raw = %s, want the base bytes", rc.raw)
	}
	if !rc.trusted {
		t.Fatal("base policy present but trusted is false")
	}
}

func spendResolved(t *testing.T, enforceCap, requireKnown bool) *config.Resolved {
	t.Helper()
	limit := 3.0
	repo, ref := config.Parse([]byte(`{"schema_version":"1","defaults":{"budget_usd":5.0}}`))
	if ref != nil {
		t.Fatalf("repo parse: %v", ref)
	}
	resolved, rerr := config.Resolve(&config.Inputs{
		Repo: repo,
		Personal: &config.PersonalSettings{Spend: config.PersonalSpend{
			BudgetUSD:            &limit,
			EnforceCap:           enforceCap,
			RequireKnownEstimate: requireKnown,
		}},
	})
	if rerr != nil {
		t.Fatalf("resolve: %v", rerr)
	}
	return resolved
}

func knownCostSession(t *testing.T, estUSD string) *session {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join(".verdict", "state", "1"), 0o755); err != nil {
		t.Fatal(err)
	}
	cost := `[{"effort":"standard","est_usd":` + estUSD + `,"models":[]}]`
	if err := os.WriteFile(filepath.Join(".verdict", "state", "1", "cost.json"), []byte(cost), 0o644); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	return &session{Human: io.Discard, Diag: io.Discard, warnings: &warnings}
}

func TestBudgetGatePersonalCeilingConsentProof(t *testing.T) {
	r := knownCostSession(t, "4.00")
	resolved := spendResolved(t, false, false)
	resolved.Spend.PersonalLimit = new(3.0)
	budget := resolveBudget(r, resolved)
	if !budget.hasBudget {
		t.Fatal("ordinary guard missing: repo budget 5.0 should arm it")
	}
	gerr := budgetGate(r, &budget, resolved, false)
	var ref *core.RefusalError
	if !errors.As(gerr, &ref) || ref.Code != "spend-capped" {
		t.Fatalf("gate without consent = %v, want spend-capped", gerr)
	}
	if gerr := budgetGate(r, &budget, resolved, true); gerr != nil {
		t.Fatalf("gate with consent = %v, want nil", gerr)
	}
	if !budget.receiptNeeded {
		t.Fatal("a consented ceiling hit armed no receipt")
	}
}

func TestBudgetGateOrdinaryGuardConsentReceipt(t *testing.T) {
	r := knownCostSession(t, "6.00")
	repo, ref := config.Parse([]byte(`{"schema_version":"1","defaults":{"budget_usd":5.0}}`))
	if ref != nil {
		t.Fatalf("repo parse: %v", ref)
	}
	resolved, rerr := config.Resolve(&config.Inputs{Repo: repo, Personal: &config.PersonalSettings{}})
	if rerr != nil {
		t.Fatalf("resolve: %v", rerr)
	}
	budget := resolveBudget(r, resolved)
	if gerr := budgetGate(r, &budget, resolved, true); gerr != nil {
		t.Fatalf("consented gate = %v, want nil", gerr)
	}
	if !budget.receiptNeeded {
		t.Fatal("consented over-budget run armed no receipt")
	}
	gerr := budgetGate(r, &budget, resolved, false)
	if gerr == nil {
		t.Fatal("unconsented over-budget run passed")
	}
	var refusal *core.RefusalError
	if !errors.As(gerr, &refusal) || refusal.Code != "budget-exceeded" {
		t.Fatalf("unconsented gate = %v, want budget-exceeded", gerr)
	}
}

func TestBudgetGateUnknownEstimate(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	var warnings []string
	r := &session{Human: io.Discard, Diag: io.Discard, warnings: &warnings}
	strict := spendResolved(t, false, true)
	budget := resolveBudget(r, strict)
	gerr := budgetGate(r, &budget, strict, false)
	if gerr == nil {
		t.Fatal("unknown estimate without consent passed")
	}
	var ref *core.RefusalError
	if !errors.As(gerr, &ref) || ref.Code != "budget-unknown" {
		t.Fatalf("unknown gate = %v, want budget-unknown", gerr)
	}
	budget = resolveBudget(r, strict)
	if gerr := budgetGate(r, &budget, strict, true); gerr != nil {
		t.Fatalf("consented strict blind run = %v, want nil with receipt", gerr)
	}
	if !budget.receiptNeeded {
		t.Fatal("consented strict blind run armed no receipt")
	}
	lax := spendResolved(t, false, false)
	lax.Spend.RequireKnownEstimate = false
	lax.Spend.PersonalLimit = nil
	budget = resolveBudget(r, lax)
	if gerr := budgetGate(r, &budget, lax, true); gerr != nil {
		t.Fatalf("consented blind run = %v, want nil with receipt", gerr)
	}
	if !budget.receiptNeeded {
		t.Fatal("consented blind run armed no receipt")
	}
}

func TestBudgetGateEnforceCap(t *testing.T) {
	r := knownCostSession(t, "6.00")
	resolved := spendResolved(t, true, false)
	resolved.Spend.PersonalLimit = nil
	for _, consent := range []bool{false, true} {
		budget := resolveBudget(r, resolved)
		gerr := budgetGate(r, &budget, resolved, consent)
		var ref *core.RefusalError
		if !errors.As(gerr, &ref) || ref.Code != "unsupported-cap" {
			t.Fatalf("enforce_cap gate (consent=%v) = %v, want unsupported-cap", consent, gerr)
		}
	}
}

func TestWithholdChunkFiles(t *testing.T) {
	diff := "diff --git a/secret/plan.md b/secret/plan.md\n--- a/secret/plan.md\n+++ b/secret/plan.md\n@@ -1 +1 @@\n-a\n+b\n" +
		"diff --git a/secret/keys/env.txt b/secret/keys/env.txt\n--- a/secret/keys/env.txt\n+++ b/secret/keys/env.txt\n@@ -1 +1 @@\n-c\n+d\n" +
		"diff --git a/notes.txt b/notes.txt\n--- a/notes.txt\n+++ b/notes.txt\n@@ -1 +1 @@\n-e\n+f\n"
	kept := config.WithoutExcludedSections(diff, []string{"secret/**"})
	if strings.Contains(kept, "secret/") {
		t.Fatalf("kept = %q, want no excluded section", kept)
	}
	table := chunkFileTableText(kept)
	if len(table) != 1 || table[0].path != "notes.txt" {
		t.Fatalf("kept = %+v, want only notes.txt", table)
	}
	if table := chunkFileTableText(config.WithoutExcludedSections(diff, nil)); len(table) != 3 {
		t.Fatalf("empty exclusions dropped files: %+v", table)
	}
}

func TestFilterDiffBytes(t *testing.T) {
	raw := "diff --git a/notes.txt b/notes.txt\n--- a/notes.txt\n+++ b/notes.txt\n@@ -1 +1 @@\n-a\n+b\n" +
		"diff --git a/secret/plan.md b/secret/plan.md\n--- a/secret/plan.md\n+++ b/secret/plan.md\n@@ -1 +1 @@\n-x\n+y\n"
	filtered := string(filterDiffBytes([]byte(raw), []string{"secret/**"}))
	if strings.Contains(filtered, "secret/plan.md") || strings.Contains(filtered, "+y") {
		t.Fatalf("excluded content survived:\n%s", filtered)
	}
	want := "diff --git a/notes.txt b/notes.txt\n--- a/notes.txt\n+++ b/notes.txt\n@@ -1 +1 @@\n-a\n+b\n"
	if filtered != want {
		t.Fatalf("filtered = %q, want %q", filtered, want)
	}
	if got := string(filterDiffBytes([]byte(raw), nil)); got != raw {
		t.Fatal("empty exclusions rewrote the diff")
	}
}

func privacySentinelDiff() string {
	return "diff --git a/notes.txt b/notes.txt\n--- a/notes.txt\n+++ b/notes.txt\n@@ -1 +1 @@\n-a\n+b\n" +
		"diff --git a/secret/plan.md b/secret/plan.md\n--- a/secret/plan.md\n+++ b/secret/plan.md\n@@ -1 +1 @@\n-x\n+ySENTINEL-ALPHA-7\n"
}

func TestPrivacySentinelAbsentFromModelFacingOutputs(t *testing.T) {
	resp := stagedPrivacyRun(t)
	assertSentinelWithheld(t, resp.Data.PromptDump)
}

func stagedPrivacyRun(t *testing.T) *Response {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	settings := `{"privacy":{"exclusions":["secret/**"]}}`
	settingsPath := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("prompts", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("prompts", "system.md"), []byte("system\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmdr := stagedLocalCommander(t, privacySentinelDiff())
	var human, diag bytes.Buffer
	var streamed []string
	flags := LocalFlags{Staged: true, ShowPrompts: true}
	req := localScriptReq(cmdr, &human, &diag, &streamed, nil, flags)
	req.SettingsPath = settingsPath
	req.JSONMode = true
	resp, err := RunLocal(context.Background(), req)
	if err != nil {
		t.Fatalf("RunLocal: %v", err)
	}
	return resp
}

func assertSentinelWithheld(t *testing.T, dump *string) {
	t.Helper()
	if dump == nil {
		t.Fatal("no prompt dump staged")
	}
	if strings.Contains(*dump, "SENTINEL-ALPHA-7") {
		t.Fatalf("sentinel reached the prompt dump:\n%s", *dump)
	}
	if !strings.Contains(*dump, "plan.txt") {
		t.Fatalf("plan surface missing from the dump:\n%s", *dump)
	}
	raw, err := os.ReadFile(filepath.Join(".verdict", "state", "local-mine", "full.diff"))
	if err != nil {
		t.Fatalf("read full.diff: %v", err)
	}
	if !strings.Contains(string(raw), "SENTINEL-ALPHA-7") {
		t.Fatal("raw bundle lost the sentinel: patch identity must stay complete")
	}
}
