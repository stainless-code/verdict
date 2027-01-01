package run

import (
	"math/big"
	"slices"
	"strings"
	"sync"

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

// pot is what --max-cost-usd leaves the reviewers that work at the same time.
// Each holds a part of it while a launch of its runs, and gives back what the
// launch did not cost. So the first launches get equal parts, and a later one
// all that is really left.
type pot struct {
	limit *big.Rat
	// working are the reviewers that have not ended.
	working map[*purse]bool
	freed   sync.Cond
	mu      sync.Mutex
}

// purse is one reviewer's hold on the pot, nil in a run without the limit.
type purse struct {
	pot *pot
	// held is what the running launch may cost, nil between two launches.
	held *big.Rat
	// share is what the latest launch was allowed, and paid what it cost.
	share *big.Rat
	paid  *big.Rat
	// moot is true once another reviewer ended at its limit: what this one
	// would check is not whole then.
	moot bool
	// waiting is true of a reviewer whose part is too small until another one
	// leaves.
	waiting bool
	// done is true of a reviewer that ended at its limit. It starts nothing more,
	// though it has not left yet.
	done bool
}

// settle takes note of a launch that has ended. The pot is locked over both
// steps: the cost must not count beside the part that was held for it. atLimit
// says that the agent ended itself there.
func (p *purse) settle(measure func() (agentusage.Measurement, bool), atLimit bool) {
	if p == nil {
		measure()
		return
	}
	p.pot.mu.Lock()
	defer p.pot.mu.Unlock()
	measured, _ := measure()
	p.paid = new(big.Rat)
	if usd, valid := spend.ParseAmount(measured.USD); valid {
		p.paid = usd
	}
	p.held, p.done = nil, atLimit
	p.pot.freed.Broadcast()
}

// leave gives back what a reviewer holds that starts no further launch.
func (p *purse) leave() {
	if p == nil {
		return
	}
	p.pot.mu.Lock()
	defer p.pot.mu.Unlock()
	p.held = nil
	delete(p.pot.working, p)
	p.pot.freed.Broadcast()
}

// draw takes the reviewer's part for its next launch.
func (p *purse) draw(st *state) *core.RefusalError {
	switch {
	case p == nil:
		return nil
	case p.moot:
		return &core.RefusalError{Message: "another reviewer ended at its limit, and a check without it would not be whole"}
	}
	p.pot.mu.Lock()
	defer p.pot.mu.Unlock()
	if p.held != nil && p.pot.covers(st.meter) {
		return st.roomFor(p.held)
	}
	p.held, p.done = nil, false
	return p.take(st)
}

// covers is false once an agent that cannot stop by itself has spent more than
// its part: what the others hold is not all there any more.
func (p *pot) covers(m *meter) bool {
	sum := m.known()
	for reviewer := range p.working {
		if reviewer.held != nil {
			sum.Add(sum, reviewer.held)
		}
	}
	return sum.Cmp(p.limit) <= 0
}

// take waits while a part is too small that may grow: another reviewer is at
// work and leaves what it does not need.
func (p *purse) take(st *state) *core.RefusalError {
	for {
		part, others := p.part(st.meter)
		ref := st.roomFor(part)
		p.waiting = ref != nil && others && !ref.CostUnknown
		switch {
		case ref == nil:
			p.held, p.share = part, part
			return nil
		case !p.waiting:
			return ref
		}
		p.pot.freed.Wait()
	}
}

// part is an equal part of what nobody holds, for this reviewer and those that
// are between two launches as well. others is true while one of them may still
// leave some: not once all of them wait, too.
func (p *purse) part(m *meter) (part *big.Rat, others bool) {
	part, between := new(big.Rat).Set(p.pot.limit), int64(1)
	part.Sub(part, m.known())
	for other := range p.pot.working {
		switch {
		case other == p, other.done:
		case other.held == nil:
			between++
			others = others || !other.waiting
		default:
			part.Sub(part, other.held)
			others = true
		}
	}
	return part.Quo(part, big.NewRat(between, 1)), others
}

// costArgs hands the limit to an agent CLI that has one of its own, so that it
// stops inside a launch and not only before the next.
func (a *launchArgs) costArgs() []string {
	if a.purse == nil || a.def.CostLimitFlag == "" || a.purse.share.Sign() <= 0 {
		return nil
	}
	return []string{a.def.CostLimitFlag, spend.FormatRat(a.purse.share)}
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
	if why := unpriceable(st.req.Env, def, st.req.PassThrough, st.prices); why != "" {
		return st.refuse(codeBudgetUnpriceable, st.unholdable(why, "run refuses before launching anything"))
	}
	if def.CostLimitFlag == "" {
		st.warn(def.Name + " has no cost limit of its own, so " + flagMaxCost + " is checked only before each launch: " +
			"one that goes past it runs to its end")
	}
	return nil
}

func (st *state) unholdable(why, so string) string {
	return why + " — " + flagMaxCost + " " + st.req.MaxCostUSD + " cannot be held, so " + so + ": " +
		UnpriceableFix(st.req, st.defs, "bound the run with --timeout and --rounds")
}

// shareCost gives reviewers that are about to work at the same time equal parts
// of what the limit still leaves.
func (st *state) shareCost(reviewers []*launchArgs) {
	limit, limited := spend.ParseAmount(st.req.MaxCostUSD)
	working := slices.DeleteFunc(slices.Clone(reviewers), func(args *launchArgs) bool { return args == nil })
	if !limited || len(working) == 0 {
		return
	}
	shared := &pot{limit: limit, working: map[*purse]bool{}}
	shared.freed.L = &shared.mu
	share := new(big.Rat).Sub(limit, st.meter.known())
	share.Quo(share, big.NewRat(int64(len(working)), 1))
	stopped := st.meter.stoppedBy()
	for _, args := range working {
		args.purse = &purse{pot: shared, held: share, share: share, moot: stopped != nil && stopped.Code == codeRunCostLimit}
		shared.working[args.purse] = true
		args.argv = argvFor(&args.def, args.model(), args.fixed(), st.req.PassThrough, args.prompt)
	}
}

// admitCost refuses a launch the limit has no room for.
func (st *state) admitCost(args *launchArgs) *core.RefusalError {
	ref := args.purse.draw(st)
	if ref == nil {
		return nil
	}
	again := ""
	if args.launches > 0 {
		again = " again"
	}
	ref.Code = codeRunCostLimit
	ref.Message = core.Msgf("%s: %s is not started%s", ref.Message, args.def.Name, again)
	st.meter.stop(ref)
	return ref
}

// leastPart is the part of what this run's launches cost on average that must
// be left for one more. A repair or a cross-check reads the same change again,
// so it costs less than a first review but never next to nothing: with less
// than a quarter it would be stopped for certain, and paid for all the same.
const leastPart = 4

// roomFor refuses a part of the limit that no launch could do with.
func (st *state) roomFor(part *big.Rat) *core.RefusalError {
	limit := flagMaxCost + " " + st.req.MaxCostUSD
	if spent, known := st.meter.total(); spent.partial || !known && st.meter.launched() {
		return &core.RefusalError{CostUnknown: true, Message: core.Msgf("a launch did not say what it cost, so %s cannot be held", limit)}
	}
	if part.Sign() <= 0 {
		return &core.RefusalError{Message: core.Msgf("%s is used up", limit)}
	}
	average := st.meter.average()
	if new(big.Rat).Mul(part, big.NewRat(leastPart, 1)).Cmp(average) >= 0 {
		return nil
	}
	return &core.RefusalError{Message: core.Msgf("%s leaves %s for the next launch, too little beside the %s that "+
		"one has cost on average", limit, usd(part), usd(average))}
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
	cost := ". This run has cost " + least + "$" + spend.DisplayUSD(spent.usd) + " in all."
	if spent.partial {
		return cost
	}
	return cost + wholeLimitAgain
}

// sayCost ends a review that had a limit with what it cost. A refusal by the
// limit says it itself.
func (st *state) sayCost(ref *core.RefusalError) {
	if ref != nil || st.req.MaxCostUSD == "" || !st.meter.launched() {
		return
	}
	spent, known := st.meter.total()
	switch {
	case !known || spent.partial:
		st.warn(core.Msgf("the agent reported no cost for a launch, so %s %s could not be checked", flagMaxCost, st.req.MaxCostUSD))
	case spend.Exceeds(spent.usd, st.req.MaxCostUSD):
		st.warn(core.Msgf("this review cost $%s, more than %s %s: the limit is checked between two launches, and inside one "+
			"only claude can stop", spend.DisplayUSD(spent.usd), flagMaxCost, st.req.MaxCostUSD))
	default:
		st.human(core.Msgf("» cost: $%s of %s %s", spend.DisplayUSD(spent.usd), flagMaxCost, st.req.MaxCostUSD))
	}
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
