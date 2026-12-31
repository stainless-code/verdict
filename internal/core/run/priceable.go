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

const codeBudgetUnpriceable = "budget-unpriceable"

const priceFixTemplate = `"spend":{"prices":{%q:{"input":1.25,"cached_input":0.125,"output":10}}}`

// Prices is the operator's price table from the settings file.
func Prices(env map[string]string) agentcatalog.Prices {
	prefs, ref := config.LoadPersonal(config.SettingsPath(env["HOME"], env["XDG_CONFIG_HOME"]))
	if ref != nil {
		return agentcatalog.Prices{}
	}
	return agentcatalog.PricesOf(prefs.Spend.Prices)
}

func admittedPrices(req *core.RunRequest) agentcatalog.Prices {
	if req.Prices != nil {
		return *req.Prices
	}
	return Prices(req.Env)
}

// Unpriceable says why a launch of req's agent cannot be priced, "" when it
// can.
func Unpriceable(req *core.RunRequest, agents []config.PersonalAgent) string {
	st := &state{req: req, defs: agents}
	def, ok := st.lookupAgent(req.Agent)
	if !ok {
		return ""
	}
	return unpriceable(req.Env, &def, req.PassThrough, admittedPrices(req))
}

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

func priced(model string, prices agentcatalog.Prices) bool {
	_, ok := prices.For(model)
	return ok
}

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
// a cap.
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
	bound := "bound the run with --timeout"
	if !st.req.SpendMeans.NoConsent {
		bound += ", or pass --consent-over-budget for this invocation"
	}
	return st.refuse(codeBudgetUnpriceable, why+" — your settings require a known estimate beside the monthly "+
		"ceiling ("+config.KnownEstimateSetting(st.req.Env)+"), so "+
		"run refuses before launching anything: "+UnpriceableFix(st.req, st.defs, bound))
}
