package run

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
)

// Dispatch launches the request's agent once with directive as its whole
// prompt, with no review directive, read-only restriction, or artifact
// contract. A refusal is the one a review launch would report for the same
// process outcome. With req.Print set the argv is resolved and returned
// without spawning anything.
func Dispatch(
	ctx context.Context, req *core.RunRequest, agents []config.PersonalAgent, directive string,
) (Dispatched, *core.RefusalError) {
	if ref := checkAgents(agents); ref != nil {
		return Dispatched{}, ref
	}
	st := &state{
		req: req, warnings: append([]string{}, req.Warnings...), defs: agents,
		meter: &meter{}, usage: &usageGate{}, prices: admittedPrices(req),
	}
	args, ref := st.dispatchArgs(ctx, directive)
	if ref != nil {
		return Dispatched{}, ref
	}
	if req.Print {
		return Dispatched{Argv: args.argv}, nil
	}
	out, ref := st.dispatchSpawn(ctx, args, directive)
	out.Argv = args.argv
	return out, ref
}

// Dispatched is what one directive launch did: the argv, whether an agent
// process started, and the spawn's measured USD when the CLI reported it.
type Dispatched struct {
	USD      string
	PricedBy string
	Argv     []string
	Ran      bool
}

func (st *state) dispatchArgs(ctx context.Context, directive string) (*launchArgs, *core.RefusalError) {
	if err := ctx.Err(); err != nil {
		return nil, st.refuse(codeCanceled, msgCanceled)
	}
	def, ref := st.agent()
	if ref != nil {
		return nil, ref
	}
	timeout, ref := st.timeout()
	if ref != nil {
		return nil, ref
	}
	args := &launchArgs{def: def, timeout: timeout}
	if !st.req.Print {
		if _, ref := st.resolve(&args.def); ref != nil {
			return nil, ref
		}
	}
	args.usage = st.usageArgs(&args.def)
	args.argv = argvFor(&args.def, "", args.fixed(), st.req.PassThrough, directive)
	return args, nil
}

func (st *state) dispatchSpawn(ctx context.Context, args *launchArgs, directive string) (Dispatched, *core.RefusalError) {
	spawn, err := st.spawnAgent(ctx, args, directive)
	out := Dispatched{Ran: !neverStarted(spawn.res, err)}
	if measured, ok := st.recordSpend(args, 1, spawn, err); ok {
		out.USD, out.PricedBy = measured.USD, measured.PricedBy
	}
	return out, st.verdict(ctx, args, spawn, err, artifactState{exists: true, regular: true, fresh: true})
}

func (st *state) admit(ctx context.Context, attempt int) *core.RefusalError {
	if st.req.Admit == nil {
		return nil
	}
	return st.req.Admit(ctx, attempt)
}

// AuthorizeSpawn admits one launch run does not price and writes its receipt.
// dir is the fetched bundle, model the model the spawn runs. A cancel or
// deadline that lands while admission waits for a lock is the canceled refusal.
func AuthorizeSpawn(
	ctx context.Context, req *core.RunRequest, dir, launchID, model string,
) ([]string, *core.RefusalError) {
	st := &state{req: req}
	warnings, ref := st.authorizeSpawn(ctx, dir, launchID, model)
	if ref != nil && ctx.Err() != nil {
		return warnings, st.refuse(codeCanceled, msgCanceled)
	}
	return warnings, ref
}

func (st *state) authorizeSpawn(ctx context.Context, dir, launchID, model string) ([]string, *core.RefusalError) {
	policy, ref := st.spawnPolicy(dir)
	if ref != nil {
		return nil, ref
	}
	if !spend.ValidLimit(policy.MonthlyCap) {
		return nil, st.refuse(codeBadFlags, "monthly spend ceiling must be a finite nonnegative USD amount")
	}
	if policy.RequireKnown && policy.MonthlyCap == "" {
		return nil, st.refuse(codeBudgetUnknown, "nothing says beforehand what an agent of the loop costs, and your "+
			"settings require that: "+
			st.turnOffKnown())
	}
	row := jq.NewObj("at", core.NowUTC(st.now()), "execution_id", launchID, "scope", spend.ScopeSpawn,
		"agent", st.req.Agent, "model", model, "projected_usd", nil, "budget_usd", budgetNumber(policy.Budget),
		"personal_limit_usd", budgetNumber(policy.Personal), "require_known_estimate", policy.RequireKnown,
		"budget_src", st.budgetSource())
	record := func() *core.RefusalError {
		return st.updateLedger(ctx, dir, func(ledger []any) []any { return append(ledger, row) })
	}
	if policy.MonthlyCap == "" {
		return nil, record()
	}
	ref = st.withinMonth(ctx, policy, &monthHold{id: spawnIDPrefix + launchID, rounds: 1}, record)
	return st.warnings, ref
}

// PriceSpawn records one admitted spawn's amount on the ledger row
// [AuthorizeSpawn] wrote for it. A missing row is left alone. The warnings say
// what the sum of the month lacks.
func PriceSpawn(
	ctx context.Context, req *core.RunRequest, dir, launchID, usd, source string,
) ([]string, *core.RefusalError) {
	st := &state{req: req}
	if !spend.ValidLimit(usd) || usd == "" {
		return nil, st.refuse(codeBadFlags, "reported spend must be a finite nonnegative USD amount")
	}
	if ref := st.updateLedger(ctx, dir, func(ledger []any) []any {
		for _, row := range ledger {
			priceRow(row, launchID, usd, source)
		}
		return ledger
	}); ref != nil {
		return nil, ref
	}
	return EndSpawn(ctx, req, dir, launchID), nil
}

// EndSpawn lets go of what the month held for one admitted spawn, and writes
// its receipt there as it stands. [PriceSpawn] does it, too: this is for a
// spawn that ended and nobody can price. The warnings say what the sum of the
// month lacks.
func EndSpawn(ctx context.Context, req *core.RunRequest, dir, launchID string) []string {
	st := &state{req: req}
	if ledger, err := spend.ReadLedger(dir); err == nil {
		st.started = startOf(ledger, launchID)
	}
	st.takeOverMonth(ctx, spawnIDPrefix+launchID)
	return st.warnings
}

func startOf(ledger []any, launchID string) time.Time {
	for _, row := range ledger {
		if textOf(row, "execution_id") == launchID {
			if at, err := time.Parse(time.RFC3339, textOf(row, "at")); err == nil {
				return at
			}
		}
	}
	return time.Time{}
}

func textOf(row any, key string) string {
	value, ok := readcommon.FieldOf(row, key).(string)
	if !ok {
		return ""
	}
	return value
}

func priceRow(row any, launchID, usd, source string) {
	obj, ok := row.(*jq.Obj)
	if !ok {
		return
	}
	if id, _ := obj.Get("execution_id"); id == launchID {
		obj.Set("projected_usd", json.Number(usd))
		obj.Set("priced_by", source)
	}
}

func (st *state) spawnPolicy(dir string) (spend.Policy, *core.RefusalError) {
	captured, _, err := config.ReadRunState(dir)
	if err != nil {
		return spend.Policy{}, captureRefusal(err)
	}
	switch {
	case captured != nil && captured.Resolved != nil:
		return st.spendPolicy(captured), nil
	case st.req.SpendPolicy != nil:
		return *st.req.SpendPolicy, nil
	}
	return spend.Policy{}, nil
}

const personalFloatBits = 64

// Personal reads the operator-defined agents and the personal spend policy
// from the prefs file only; a repository config can never define an agent.
func Personal(env map[string]string) ([]config.PersonalAgent, *spend.Policy, *core.RefusalError) {
	prefs, ref := config.LoadPersonal(config.SettingsPath(env["HOME"], env["XDG_CONFIG_HOME"]))
	if ref != nil {
		return nil, nil, ref
	}
	return prefs.Agents, personalPolicy(prefs.Spend), nil
}

func personalPolicy(settings config.PersonalSpend) *spend.Policy {
	if settings.BudgetUSD == nil && settings.MonthlyBudgetUSD == nil &&
		!settings.RequireKnownEstimate && !settings.EnforceCap {
		return nil
	}
	policy := &spend.Policy{RequireKnown: settings.RequireKnownEstimate, EnforceCap: settings.EnforceCap}
	if settings.BudgetUSD != nil {
		policy.Personal = strconv.FormatFloat(*settings.BudgetUSD, 'f', -1, personalFloatBits)
	}
	if settings.MonthlyBudgetUSD != nil {
		policy.MonthlyCap = strconv.FormatFloat(*settings.MonthlyBudgetUSD, 'f', -1, personalFloatBits)
		policy.Monthly = &spend.MonthlyLimits{Yours: policy.MonthlyCap}
	}
	return policy
}
