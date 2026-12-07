package run

import (
	"fmt"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/agentusage"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/mcpconfig"
)

// codeBudgetUnpriceable refuses a cost-capped launch verdict could not price,
// before it spends anything.
const codeBudgetUnpriceable = "budget-unpriceable"

// priceFixTemplate is the settings snippet a token-only agent's spend is
// priced with: the exact shape, keyed by the model the launch runs, quoted so
// no model name can break out of the key.
const priceFixTemplate = `"spend":{"prices":{%q:{"input":1.25,"cached_input":0.125,"output":10}}}`

// Prices is the operator's price table from the settings file. Verdict ships
// no prices: a CLI that reports its own cost needs none, and one that reports
// only token usage is priced only from what the operator set here. A settings
// file that cannot be read prices nothing; the verb that reads it refuses on
// its own.
func Prices(env map[string]string) agentcatalog.Prices {
	prefs, ref := config.LoadPersonal(config.SettingsPath(env["HOME"], env["XDG_CONFIG_HOME"]))
	if ref != nil {
		return agentcatalog.Prices{}
	}
	return agentcatalog.PricesOf(prefs.Spend.Prices)
}

// admittedPrices is the table req was admitted under, else the settings file's.
func admittedPrices(req *core.RunRequest) agentcatalog.Prices {
	if req.Prices != nil {
		return *req.Prices
	}
	return Prices(req.Env)
}

// Unpriceable says why a launch of req's agent cannot be priced, "" when it
// can: its CLI reports its own cost (claude, opencode, pi), or it reports
// token usage and runs a model the operator priced in settings (codex with
// its model named by -m/--model or its config.toml). A cost cap cannot be
// enforced over a launch it cannot price, so a capped run or loop refuses it
// before the first spawn. An unknown agent is the launch's own refusal, "".
func Unpriceable(req *core.RunRequest, agents []config.PersonalAgent) string {
	st := &state{req: req, defs: agents}
	def, ok := st.lookupAgent(req.Agent)
	if !ok {
		return ""
	}
	return unpriceable(req.Env, &def, req.PassThrough, admittedPrices(req))
}

// unpriceable is Unpriceable for one resolved row and its `--` tail.
func unpriceable(env map[string]string, def *agentcatalog.Launch, passthrough []string,
	prices agentcatalog.Prices,
) string {
	switch {
	case def.Usage == nil:
		return def.Name + " reports neither its cost nor token usage verdict can price"
	case spellsUsageFlag(def.Usage.Args, passthrough):
		return "your `--` arguments choose " + def.Name + "'s output format, so its cost is not measured"
	case def.Usage.Format != agentcatalog.UsageCodexJSONL:
		return ""
	}
	return unpricedModel(env, def, passthrough, prices)
}

// unpricedModel says why a token-only launch's model has no price, "" when it
// has one.
func unpricedModel(env map[string]string, def *agentcatalog.Launch, passthrough []string,
	prices agentcatalog.Prices,
) string {
	model, why := agentusage.CodexModelWhy(mcpconfig.CodexHome(env), slices.Concat(def.Args, passthrough))
	switch {
	case why != "":
		return def.Name + " reports only token usage and verdict cannot price it: " + why
	case !prices.Priced():
		return def.Name + " reports only token usage and verdict ships no prices, so " + def.Name +
			" on " + model + " cannot be priced under spend.prices"
	case !priced(model, prices):
		return def.Name + "'s model " + model + " has no price under spend.prices in your settings"
	}
	return ""
}

// priced reports whether the operator's price table carries model.
func priced(model string, prices agentcatalog.Prices) bool {
	_, ok := prices.For(model)
	return ok
}

// spellsUsageFlag reports whether the operator's `--` tail names the row's
// structured-output flag, which drops verdict's request for it.
func spellsUsageFlag(usage, passthrough []string) bool {
	if len(usage) == 0 {
		return false
	}
	flag := usageFlag(usage)
	for _, arg := range passthrough {
		if name, _, _ := strings.Cut(arg, "="); name == flag {
			return true
		}
	}
	return false
}

// UnpriceableFix is the refusal's remedy for an agent it cannot price under
// a cap: removing an output-format override when that is the cause; else the
// settings snippet that prices the model it runs, or an agent that reports its
// own cost; and bound, how the run stays bounded without the cap.
func UnpriceableFix(req *core.RunRequest, agents []config.PersonalAgent, bound string) string {
	fix := "review with an agent whose CLI reports its cost (claude, opencode, pi)"
	if req.Agent == nameCodex {
		fix = codexPriceFix(req, agents) + "; or " + fix
	}
	if override := overrideFix(req, agents); override != "" {
		fix = override
	}
	return fix + "; or drop the cap and " + bound
}

// overrideFix is the remedy for a `--` tail that chose the output format, ""
// when none did. A token-only agent whose model also has no price is asked for
// both, so removing the flag is not followed by a second refusal.
func overrideFix(req *core.RunRequest, agents []config.PersonalAgent) string {
	st := &state{req: req, defs: agents}
	def, ok := st.lookupAgent(req.Agent)
	if !ok || def.Usage == nil || !spellsUsageFlag(def.Usage.Args, req.PassThrough) {
		return ""
	}
	fix := "remove " + usageFlag(def.Usage.Args) + " from your `--` arguments, so verdict can request " +
		"the output it measures"
	if def.Usage.Format == agentcatalog.UsageCodexJSONL &&
		unpricedModel(req.Env, &def, req.PassThrough, admittedPrices(req)) != "" {
		fix += ", and " + codexPriceFix(req, agents)
	}
	return fix
}

// codexPriceFix names the exact settings snippet that prices the model codex
// runs, and — when the launch names no model at all — the flag that names one.
func codexPriceFix(req *core.RunRequest, agents []config.PersonalAgent) string {
	st := &state{req: req, defs: agents}
	def, ok := st.lookupAgent(req.Agent)
	model := ""
	if ok {
		model, _ = spawnModel(req.Env, &def, "", req.PassThrough)
	}
	if model == "" {
		return "name codex's model (`-- -m <model>`, or `model` in its config.toml unless the run is " +
			"--oss) and price it under " +
			"spend.prices in your settings: " + fmt.Sprintf(priceFixTemplate, "<model>")
	}
	return "price " + model + " under spend.prices in your settings: " + fmt.Sprintf(priceFixTemplate, model)
}

// refuseUnpriceable refuses a run whose monthly ceiling requires a known
// estimate but whose agent launch cannot be priced: its spend would land in
// the month as unknown, so nothing could enforce the ceiling. Consent for the
// invocation accepts unknown spend, as it does for an unknown estimate.
func (st *state) refuseUnpriceable(monthlyCap string, requireKnown bool) *core.RefusalError {
	if monthlyCap == "" || !requireKnown || st.req.ConsentOverBudget {
		return nil
	}
	def, ok := st.lookupAgent(st.req.Agent)
	if !ok {
		return nil
	}
	why := unpriceable(st.req.Env, &def, st.req.PassThrough, st.prices)
	if why == "" {
		return nil
	}
	return st.refuse(codeBudgetUnpriceable, why+" — the monthly ceiling requires a known estimate, so "+
		"run refuses before launching anything: "+UnpriceableFix(st.req, st.defs, "bound the run with --timeout, "+
		"or pass --consent-over-budget for this invocation"))
}
