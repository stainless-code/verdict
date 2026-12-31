package run

import (
	"math/big"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/agentusage"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/spend"
)

const (
	codeRunCostLimit = "run-cost-limit"
	flagMaxCost      = "--max-cost-usd"
	wholeLimitAgain  = " Every run has the whole limit to itself, a resumed one too: raise it where one reviewer needs more."
)

// purse is what --max-cost-usd leaves one reviewer over all its launches. It is
// nil in a run without the limit.
type purse struct {
	share *big.Rat
	paid  *big.Rat
	// blind is true once a launch did not say what it cost.
	blind bool
	// moot is true once another reviewer ended at its limit: what this one
	// would check is not whole then.
	moot bool
}

func (p *purse) left() *big.Rat { return new(big.Rat).Sub(p.share, p.paid) }

func (p *purse) pay(measured agentusage.Measurement, ok bool) {
	if p == nil {
		return
	}
	usd, valid := spend.ParseAmount(measured.USD)
	if !ok || !valid {
		p.blind = true
		return
	}
	p.paid.Add(p.paid, usd)
}

// costArgs hands the limit to an agent CLI that has one of its own, so that it
// stops inside a launch and not only before the next.
func (a *launchArgs) costArgs() []string {
	if a.purse == nil || a.def.CostLimitFlag == "" || a.purse.left().Sign() <= 0 {
		return nil
	}
	return []string{a.def.CostLimitFlag, spend.FormatRat(a.purse.left())}
}

// settleCostLimit refuses a limit that verdict could not hold, before anything
// is paid for.
func (st *state) settleCostLimit(def *agentcatalog.Launch) *core.RefusalError {
	raw := st.req.MaxCostUSD
	if raw == "" {
		return nil
	}
	if usd, ok := spend.ParseAmount(raw); !ok || usd.Sign() <= 0 {
		return st.refuse(codeBadFlags, core.Msgf("%s must be a positive dollar amount, got '%s'", flagMaxCost, raw))
	}
	if own := def.CostLimitFlag; own != "" && spellsUsageFlag([]string{own}, st.req.PassThrough) {
		return st.refuse(codeBadFlags, flagMaxCost+" already hands "+def.Name+" its "+own+
			", and the one after -- would replace it: pass one of the two")
	}
	if st.req.Print {
		return nil
	}
	return st.settleUnlimited(def)
}

// settleUnlimited is about an agent that does not hold the limit by itself:
// verdict has to know what its launches cost, and says what it cannot stop.
func (st *state) settleUnlimited(def *agentcatalog.Launch) *core.RefusalError {
	raw := st.req.MaxCostUSD
	if why := unpriceable(st.req.Env, def, st.req.PassThrough, st.prices); why != "" {
		return st.refuse(codeBudgetUnpriceable, why+" — "+flagMaxCost+" "+raw+" cannot be held, so run refuses before "+
			"launching anything: "+UnpriceableFix(st.req, st.defs, "bound the run with --timeout and --rounds"))
	}
	if def.CostLimitFlag == "" {
		st.warn(def.Name + " has no cost limit of its own, so " + flagMaxCost + " is checked only before each launch: " +
			"one that goes past it runs to its end")
	}
	return nil
}

// shareCost splits what the limit still leaves between reviewers that are about
// to work at the same time, so that together they stay below it.
func (st *state) shareCost(reviewers []*launchArgs) {
	working := []*launchArgs{}
	for _, args := range reviewers {
		if args != nil {
			working = append(working, args)
		}
	}
	if st.req.MaxCostUSD == "" || len(working) == 0 {
		return
	}
	left, blind := st.costLeft()
	share := new(big.Rat).Quo(left, big.NewRat(int64(len(working)), 1))
	stopped := st.meter.stoppedBy()
	for _, args := range working {
		args.purse = &purse{share: share, paid: new(big.Rat), blind: blind, moot: stopped != nil && stopped.Code == codeRunCostLimit}
		args.argv = argvFor(&args.def, args.model(), args.fixed(), st.req.PassThrough, args.prompt)
	}
}

// costLeft is what the run may still cost, and whether a launch did not say.
func (st *state) costLeft() (left *big.Rat, blind bool) {
	left, ok := spend.ParseAmount(st.req.MaxCostUSD)
	if !ok {
		return new(big.Rat), false
	}
	spent, known := st.meter.total()
	if usd, ok := spend.ParseAmount(spent.usd); known && ok {
		left = new(big.Rat).Sub(left, usd)
	}
	return left, spent.partial || !known && st.meter.launched()
}

// admitCost refuses a launch the limit has no room for.
func (st *state) admitCost(args *launchArgs) *core.RefusalError {
	if args.purse == nil {
		return nil
	}
	name, limit := args.def.Name, flagMaxCost+" "+st.req.MaxCostUSD
	var ref *core.RefusalError
	switch {
	case args.purse.moot:
		ref = st.refuse(codeRunCostLimit, "another reviewer ended at its limit, so "+name+
			" is not started for a check that would not be whole")
	case args.purse.blind:
		ref = st.refuse(codeRunCostLimit, "a launch of "+name+" did not say what it cost, so "+limit+
			" cannot be held: "+name+" is not started again")
	case args.purse.left().Sign() > 0:
		return nil
	case args.purse.paid.Sign() == 0:
		ref = st.refuse(codeRunCostLimit, limit+" is used up, so "+name+" is not started for what is left to do")
	default:
		ref = st.refuse(codeRunCostLimit, name+" has cost "+usd(args.purse.paid)+" of the "+usd(args.purse.share)+
			" that "+limit+" leaves it, so it is not started again")
	}
	st.meter.stop(ref)
	return ref
}

// stoppedAtCost is the refusal of a reviewer whose CLI ended itself at the
// limit it was handed.
func (st *state) stoppedAtCost(args *launchArgs) *core.RefusalError {
	ref := st.refuse(codeRunCostLimit, args.def.Name+" stopped at its limit before it finished: "+flagMaxCost+" "+
		st.req.MaxCostUSD+" left it "+usd(args.purse.share)+", and it has cost "+usd(args.purse.paid))
	st.meter.stop(ref)
	return ref
}

func usd(amount *big.Rat) string { return "$" + spend.DisplayUSD(spend.FormatRat(amount)) }

// costSoFar says what the whole run cost, for a refusal that ends it.
func (st *state) costSoFar() string {
	spent, ok := st.meter.total()
	if !ok || spent.usd == "" {
		return ""
	}
	least := ""
	if spent.partial {
		least = "at least "
	}
	return ". This run has cost " + least + "$" + spend.DisplayUSD(spent.usd) + " in all." + wholeLimitAgain
}

// limitFirst is the refusal of a run that a limit stopped: what stopped the
// review is the limit, and ref is what is missing for it.
func (st *state) limitFirst(ref *core.RefusalError) *core.RefusalError {
	stopped := st.meter.stoppedBy()
	if ref == nil || stopped == nil || ref.Code == codeCanceled {
		return ref
	}
	first := *stopped
	cost := ""
	if first.Code == codeRunCostLimit {
		cost = st.costSoFar()
	}
	missing, same := strings.CutPrefix(ref.Message, stopped.Message)
	if !same {
		missing = "\n" + missing
	}
	first.Message = core.Msgf("%s%s%s", core.Trusted(first.Message), cost, core.Trusted(missing))
	return &first
}
