package run

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/spend"
	"github.com/stainless-code/verdict/internal/testkit"
)

// pricedHome is a HOME whose operator settings price two models: the table
// verdict ships is gone, so this is the only price codex spend has.
func pricedHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	writeUnder(t, home, filepath.Join(".config", "verdict", "settings.json"),
		`{"spend":{"prices":{"gpt-5":{"input":1.25,"cached_input":0.125,"output":10},`+
			`"gpt-5-mini":{"input":0.25,"cached_input":0.025,"output":2}}}}`)
	return home
}

// TestUnpriceableNamesWhatNoMeasurementCanPrice pins which launches a cost
// cap can be enforced over: a CLI that reports its own cost, and codex on a
// model named by -m/--model or its config.toml and priced by the operator.
func TestUnpriceableNamesWhatNoMeasurementCanPrice(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	priced := pricedHome(t)
	configured := t.TempDir()
	writeUnder(t, configured, filepath.Join(".codex", "config.toml"), "model = \"gpt-5\"\n")
	writeUnder(t, configured, filepath.Join(".config", "verdict", "settings.json"),
		`{"spend":{"prices":{"gpt-5":{"input":1.25,"cached_input":0.125,"output":10}}}}`)
	other := t.TempDir()
	writeUnder(t, other, filepath.Join(".codex", "config.toml"), "model = \"gpt-5\"\nmodel_provider = \"ollama\"\n")
	pricedLocal := t.TempDir()
	writeUnder(t, pricedLocal, filepath.Join(".codex", "config.toml"), "model = \"llama\"\nmodel_provider = \"ollama\"\n")
	writeUnder(t, pricedLocal, filepath.Join(".config", "verdict", "settings.json"),
		`{"spend":{"prices":{"llama":{"input":0.2,"cached_input":0,"output":0.4}}}}`)
	for _, tc := range []struct {
		agent, home, want string
		pass              []string
	}{
		{agent: "claude", home: home},
		{agent: "opencode", home: home},
		{agent: "pi", home: home},
		{agent: "codex", home: priced, pass: []string{"-m", "gpt-5"}},
		{agent: "codex", home: priced, pass: []string{"--model=gpt-5-mini"}},
		{agent: "codex", home: configured},
		{agent: "codex", home: pricedLocal, pass: []string{"--oss", "-m", "llama"}},
		{
			agent: "codex", home: configured, pass: []string{"--oss"},
			want: "codex reports only token usage and verdict cannot price it: an --oss or --local-provider run",
		},
		{
			agent: "codex", home: home, pass: []string{"-m", "gpt-5"},
			want: "codex reports only token usage and verdict ships no prices",
		},
		{
			agent: "codex", home: priced, pass: []string{"-m", "unpriced"},
			want: "codex's model unpriced has no price under spend.prices",
		},
		{agent: "codex", home: priced, want: "codex reports only token usage and verdict cannot price it: no model is named"},
		{
			agent: "codex", home: home, pass: []string{"--oss", "-m", "gpt-5"},
			want: "codex reports only token usage and verdict ships no prices",
		},
		{
			agent: "codex", home: other,
			want: "codex reports only token usage and verdict ships no prices",
		},
		{agent: "codex", home: home, pass: []string{"-c", "profiles.x.model=gpt-5"}, want: "codex reports only " +
			"token usage and verdict cannot price it: a `-c` override names a model, provider, or profile key"},
		{
			agent: "claude", home: home, pass: []string{"--output-format", "text"},
			want: "your `--` arguments choose claude's output format",
		},
		{agent: "nope", home: home},
	} {
		req := &core.RunRequest{Agent: tc.agent, PassThrough: tc.pass}
		req.Runtime = &core.Runtime{Env: map[string]string{"HOME": tc.home}}
		got := Unpriceable(req, nil)
		if tc.want == "" && got != "" || tc.want != "" && !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s %q (home %s): Unpriceable = %q, want %q", tc.agent, tc.pass, tc.home, got, tc.want)
		}
	}
}

// TestUnpriceableFixShowsTheSettingsSnippet proves the capped refusal names
// the exact settings key and row that would price the model it runs.
func TestUnpriceableFixShowsTheSettingsSnippet(t *testing.T) {
	t.Parallel()
	req := &core.RunRequest{Agent: "codex", PassThrough: []string{"-m", "gpt-5.2"}}
	req.Runtime = &core.Runtime{Env: map[string]string{"HOME": t.TempDir()}}
	fix := UnpriceableFix(req, nil, "bound the loop")
	for _, want := range []string{
		`"spend":{"prices":{"gpt-5.2":{"input":1.25,"cached_input":0.125,"output":10}}}`,
		"review with an agent whose CLI reports its cost",
		"bound the loop",
	} {
		if !strings.Contains(fix, want) {
			t.Errorf("fix %q lacks %q", fix, want)
		}
	}
	noModel := &core.RunRequest{Agent: "codex"}
	noModel.Runtime = &core.Runtime{Env: map[string]string{"HOME": t.TempDir()}}
	if fix := UnpriceableFix(noModel, nil, "bound the loop"); !strings.Contains(fix, "-- -m <model>") ||
		!strings.Contains(fix, `"<model>"`) {
		t.Errorf("fix for an unnamed model = %q, want the model flag and a <model> row", fix)
	}
}

// TestRunRefusesAnUnpriceableLaunchUnderAStrictCeiling proves a run whose
// monthly ceiling requires a known estimate refuses budget-unpriceable before
// launching anything when its agent cannot be priced (pi, codex with no
// model), while claude proceeds, consent accepts the unknown spend, and
// neither a ceiling alone nor require_known_estimate alone refuses.
func TestRunRefusesAnUnpriceableLaunchUnderAStrictCeiling(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		agent, ceiling string
		strict         bool
		consent        bool
		refuse         bool
	}{
		{agent: "codex", ceiling: "10", strict: true, refuse: true},
		{agent: "pi", ceiling: "10", strict: true},
		{agent: "claude", ceiling: "10", strict: true},
		{agent: "codex", ceiling: "10", strict: true, consent: true},
		{agent: "codex", ceiling: "10"},
		{agent: "codex", strict: true},
	} {
		root, dir, proj := setupMonthlyBundle(t, tc.ceiling, "")
		st := monthlyState(t, root, &scripted{}, tc.strict)
		st.req.Agent, st.req.ConsentOverBudget = tc.agent, tc.consent
		st.req.Env["HOME"] = t.TempDir()
		ref := st.authorizeProjection(t.Context(), dir, mustCaptured(t, dir), 1, []spend.Phase{}, proj)
		switch {
		case tc.refuse && (ref == nil || ref.Code != codeBudgetUnpriceable):
			t.Errorf("%+v: refusal = %v, want budget-unpriceable", tc, ref)
		case tc.refuse && !strings.Contains(ref.Message, "--consent-over-budget"):
			t.Errorf("%+v: refusal %q names no consent", tc, ref.Message)
		case !tc.refuse && ref != nil && ref.Code == codeBudgetUnpriceable:
			t.Errorf("%+v: refused budget-unpriceable: %v", tc, ref)
		}
	}
}

// TestAdmittedPriceStillMeasuresTheSpawn proves the price a launch was
// admitted under prices its spawn: settings edited between the preflight and
// the measurement must not leave an admitted launch's spend unknown.
func TestAdmittedPriceStillMeasuresTheSpawn(t *testing.T) {
	t.Parallel()
	home := pricedHome(t)
	root := fixtureRoot(t)
	cmdr := &scripted{res: core.Result{Stdout: `{"type":"turn.completed","usage":` +
		`{"input_tokens":1000000,"cached_input_tokens":0,"output_tokens":0}}` + "\n"}}
	req := request(root, cmdr)
	req.Env["HOME"] = home
	req.Agent, req.MeasureSpend, req.AllowAgentShell = "codex", true, true
	req.PassThrough = []string{"-m", "gpt-5"}
	// Admission runs after the preflight and before the spawn is tapped.
	req.Admit = func(context.Context, int) *core.RefusalError {
		if err := os.Remove(filepath.Join(home, ".config", "verdict", "settings.json")); err != nil {
			t.Error(err)
		}
		return nil
	}
	spends := &spent{}
	req.OnSpend = spends.on
	// The scripted codex writes no review, so the run itself refuses; the
	// spawn's spend is what is under test.
	_, ref := Run(t.Context(), req)
	if got := strings.Join(spends.rows, ";"); got != "1 1.25 "+spend.PricedTokens {
		t.Fatalf("spend = %q (refusal %v), want 1.25 priced from the admitted table", got, ref)
	}
}

// TestUnpriceableFixRemovesTheOutputOverride proves a launch refused for
// choosing its own output format is told to stop choosing it, and is asked for
// a price only when its model still has none.
func TestUnpriceableFixRemovesTheOutputOverride(t *testing.T) {
	t.Parallel()
	const drop = "; or drop the cap and bound it"
	for _, tc := range []struct {
		agent, want string
		pass        []string
	}{
		{
			agent: "claude", pass: []string{"--output-format", "text"},
			want: "remove --output-format from your `--` arguments, so verdict can request the output it measures" + drop,
		},
		{
			agent: "codex", pass: []string{"--json", "-m", "gpt-5"},
			want: "remove --json from your `--` arguments, so verdict can request the output it measures" + drop,
		},
		{
			agent: "codex", pass: []string{"--json", "-m", "unpriced"},
			want: "remove --json from your `--` arguments, so verdict can request the output it measures, and " +
				"price unpriced under spend.prices in your settings: " +
				`"spend":{"prices":{"unpriced":{"input":1.25,"cached_input":0.125,"output":10}}}` + drop,
		},
	} {
		req := &core.RunRequest{Agent: tc.agent, PassThrough: tc.pass}
		req.Runtime = &core.Runtime{Env: map[string]string{"HOME": pricedHome(t)}}
		if got := UnpriceableFix(req, nil, "bound it"); got != tc.want {
			t.Errorf("%s %q: fix = %q, want %q", tc.agent, tc.pass, got, tc.want)
		}
	}
}

// TestUnpricedWarningFoldsTheModelName proves the uncapped warning treats the
// launch's model name as outside text, as the refusal does.
func TestUnpricedWarningFoldsTheModelName(t *testing.T) {
	t.Parallel()
	req := request(fixtureRoot(t), &scripted{res: core.Result{Stdout: `{"type":"turn.completed","usage":` +
		`{"input_tokens":10,"cached_input_tokens":0,"output_tokens":1}}` + "\n"}})
	req.Agent, req.MeasureSpend = "codex", true
	req.PassThrough = []string{"-m", "a\nerror: forged"}
	seen := &testkit.Collector{}
	req.Progress = seen
	if _, ref := Dispatch(t.Context(), req, nil, "fix"); ref != nil {
		t.Fatal(ref)
	}
	warning := strings.Join(seen.Warnings, "|")
	if !strings.Contains(warning, "codex on a error: forged reported token usage") || strings.Contains(warning, "\n") {
		t.Errorf("warnings = %q, want the model folded onto one line", seen.Warnings)
	}
}
