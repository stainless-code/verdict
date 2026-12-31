package spend

import (
	"math/big"
	"time"

	"github.com/stainless-code/verdict/internal/jq"
)

const fieldScope = "scope"

// ScopeInvocation marks the ledger row one `run` invocation writes when it
// authorizes its launches; the run settles it in place with the spend its
// spawns measured.
const ScopeInvocation = "invocation"

// Measured is one bundle's spend the agent CLIs' own output priced: the
// exact sum of its measured ledger rows and how many rows contributed.
type Measured struct {
	USD  string
	Rows int
	// Partial counts the rows of runs some of whose launches did not say what
	// they cost. With any, USD is the least the bundle cost.
	Partial int
}

// MeasuredRow is one ledger row priced from the agent CLI's own output.
type MeasuredRow struct {
	USD       *big.Rat
	Execution string
	Scope     string
	Partial   bool
}

// MeasuredSpend reads a bundle's budget.json and sums its measured rows.
func MeasuredSpend(bundleDir string) Measured {
	return SumMeasured(BundleMeasuredRows(bundleDir))
}

// BundleMeasuredRows reads a bundle's budget.json measured rows; nil when the
// ledger is absent or unreadable. It describes a bundle and enforces nothing.
func BundleMeasuredRows(bundleDir string) []MeasuredRow {
	return MeasuredRows(readLedger(bundleDir))
}

// MeasuredRows picks the ledger rows the agent CLI's own output priced
// (measured or token-priced), one per invocation the way the month-to-date
// scan dedupes them. Projections, self-reports, and launches that never
// started are not measured spend and stay out.
func MeasuredRows(ledger []any) []MeasuredRow {
	seen := map[string]bool{}
	var rows []MeasuredRow
	for _, row := range ledger {
		obj, ok := row.(*jq.Obj)
		if !ok {
			continue
		}
		usd, partial, ok := measuredAmountOf(obj)
		if !ok || isDuplicate(obj, seen) {
			continue
		}
		rows = append(rows, MeasuredRow{
			USD: usd, Partial: partial, Execution: stringFieldOf(obj, fieldExecutionID), Scope: stringFieldOf(obj, fieldScope),
		})
	}
	return rows
}

// SumMeasured totals measured rows exactly; USD is "" when none contributed.
func SumMeasured(rows []MeasuredRow) Measured {
	if len(rows) == 0 {
		return Measured{}
	}
	sum, partial := new(big.Rat), 0
	for _, row := range rows {
		sum.Add(sum, row.USD)
		if row.Partial {
			partial++
		}
	}
	return Measured{USD: FormatRat(sum), Rows: len(rows), Partial: partial}
}

func measuredAmountOf(obj *jq.Obj) (usd *big.Rat, partial, ok bool) {
	if settledMeasured(obj) {
		projected, _ := obj.Get("projected_usd")
		usd, ok = ratOfJSONNumber(projected)
		return usd, false, ok
	}
	usd, ok = measuredAtLeast(obj)
	return usd, true, ok
}

// DisplayUSD renders an exact USD literal at the precision every money line
// prints: rounded half away from zero to four decimals, trailing zeros
// trimmed. An agent CLI's float noise (1.30604299999999994) stays in the
// receipt, where the month-to-date sum needs it exact, and out of the line a
// person reads. A literal that does not parse is returned unchanged.
func DisplayUSD(lit string) string {
	rat, ok := ParseAmount(lit)
	if !ok {
		return lit
	}
	return roundUSD(rat, false)
}

func roundUSD(rat *big.Rat, up bool) string {
	scaled := new(big.Rat).Mul(rat, big.NewRat(decimalPrecision, 1))
	num, den := scaled.Num(), scaled.Denom()
	quo, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	switch {
	case up && rem.Sign() != 0:
		quo.Add(quo, big.NewInt(1))
	case !up && new(big.Int).Mul(rem, big.NewInt(mtdBigTwo)).Cmp(den) >= 0:
		quo.Add(quo, big.NewInt(1))
	}
	return FormatRat(new(big.Rat).SetFrac(quo, big.NewInt(decimalPrecision)))
}

// InvocationRun is one two-finder execution as its invocation receipts price
// it: the measured spend summed over every invocation, and whether every
// invocation settled. A resumed execution is one run, however many
// invocations it took.
type InvocationRun struct {
	USD       *big.Rat
	Execution string
	Complete  bool
}

// InvocationRuns groups a bundle's invocation receipts by execution, in
// ledger order, keeping only executions with at least one measured or
// token-priced invocation. An execution with any invocation still unsettled
// is not Complete: its USD is a known lower bound, not its price.
func InvocationRuns(bundleDir string) []InvocationRun {
	ledger := readLedger(bundleDir)
	acc := runAccumulator{
		seen: map[string]bool{}, index: map[string]int{}, pending: map[string]int{}, said: bundleSelfReports(bundleDir, ledger),
	}
	for _, row := range ledger {
		if obj, ok := row.(*jq.Obj); ok {
			acc.add(obj)
		}
	}
	acc.settlePending()
	out := acc.runs[:0]
	for i := range acc.runs {
		if acc.priced[i] {
			out = append(out, acc.runs[i])
		}
	}
	return out
}

type runAccumulator struct {
	seen    map[string]bool
	index   map[string]int
	pending map[string]int
	said    *selfReports
	runs    []InvocationRun
	priced  []bool
}

func (a *runAccumulator) add(obj *jq.Obj) {
	if stringFieldOf(obj, fieldScope) != ScopeInvocation {
		return
	}
	i := a.slot(stringFieldOf(obj, fieldExecutionID))
	if said := a.said.byReceipt[obj]; said != nil && measuredSome(obj) {
		usd, whole := said.cost(obj)
		a.runs[i] = InvocationRun{USD: usd, Execution: a.runs[i].Execution, Complete: whole}
		a.priced[i] = true
		return
	}
	usd, settled := settledAmount(obj)
	if !settled {
		a.pend(obj, i)
		a.addPart(obj, i)
		return
	}
	if isDuplicate(obj, a.seen) {
		return
	}
	if stringFieldOf(obj, "priced_by") != PricedNotStarted {
		a.runs[i].USD.Add(a.runs[i].USD, usd)
		a.priced[i] = true
	}
}

func (a *runAccumulator) addPart(obj *jq.Obj, i int) {
	if part, ok := measuredAtLeast(obj); ok {
		a.runs[i].USD.Add(a.runs[i].USD, part)
		a.priced[i] = true
	}
}

func (a *runAccumulator) pend(obj *jq.Obj, i int) {
	key := budgetDedupeKey(obj)
	if key == "" {
		a.runs[i].Complete = false
		return
	}
	a.pending[key] = i
}

func (a *runAccumulator) settlePending() {
	for key, i := range a.pending {
		if !a.seen[key] {
			a.runs[i].Complete = false
		}
	}
}

func (a *runAccumulator) slot(exec string) int {
	if i, ok := a.index[exec]; ok {
		return i
	}
	a.index[exec] = len(a.runs)
	a.runs = append(a.runs, InvocationRun{USD: new(big.Rat), Execution: exec, Complete: true})
	a.priced = append(a.priced, false)
	return len(a.runs) - 1
}

func settledAmount(obj *jq.Obj) (*big.Rat, bool) {
	if !settledMeasured(obj) && stringFieldOf(obj, "priced_by") != PricedNotStarted {
		return nil, false
	}
	projected, _ := obj.Get("projected_usd")
	return ratOfJSONNumber(projected)
}

// InvocationOwner reports, for one bundle, whether a measured two-finder
// execution already counts a self-reported cost record. An execution with any
// measured invocation is counted once from its receipts (at least its
// measured sum), so the record is owned when it names such an execution, or,
// naming none, when the latest invocation row at or before it (any, when the
// record carries no readable time) belongs to one. A self-report is never an
// extra run beside measured spend of the same execution. A run with one finder
// owns the record that was written in it.
func InvocationOwner(bundleDir string) func(exec string, at any) bool {
	ledger := readLedger(bundleDir)
	measured, untimed := measuredExecutions(ledger)
	o := ownership{
		owners: invocationOwners(ledger), measured: measured, untimed: untimed, said: bundleSelfReports(bundleDir, ledger),
	}
	return o.owns
}

func measuredExecutions(ledger []any) (measured map[string]bool, untimed bool) {
	measured = map[string]bool{}
	for _, row := range ledger {
		obj, ok := row.(*jq.Obj)
		if !ok || stringFieldOf(obj, fieldScope) != ScopeInvocation || oneFinder(obj) || !measuredSome(obj) {
			continue
		}
		measured[stringFieldOf(obj, fieldExecutionID)] = true
		at, _ := obj.Get("at")
		if _, timed := atTimeOf(at); !timed {
			untimed = true
		}
	}
	return measured, untimed
}

type ownership struct {
	said     *selfReports
	measured map[string]bool
	owners   []ledgerOwner
	untimed  bool
}

func (o ownership) owns(exec string, at any) bool {
	if receipt := o.said.byKey[recordKey{exec: exec, at: atString(at)}]; receipt != nil {
		return measuredSome(receipt)
	}
	if exec != unidentifiedExecID {
		return o.measured[exec]
	}
	when, timed := atTimeOf(at)
	if !timed {
		return len(o.measured) > 0
	}
	latest := latestOwnerAt(o.owners, when)
	if latest == nil {
		return o.untimed
	}
	return o.measured[latest.exec]
}

func invocationOwners(ledger []any) []ledgerOwner {
	var owners []ledgerOwner
	for _, row := range ledger {
		obj, ok := row.(*jq.Obj)
		if !ok || stringFieldOf(obj, fieldScope) != ScopeInvocation || oneFinder(obj) {
			continue
		}
		if owner, ok := ledgerOwnerOf(obj); ok {
			owners = append(owners, owner)
		}
	}
	return owners
}

func latestOwnerAt(owners []ledgerOwner, when time.Time) *ledgerOwner {
	var latest *ledgerOwner
	for i := range owners {
		row := &owners[i]
		if !row.at.After(when) && (latest == nil || row.at.After(latest.at)) {
			latest = row
		}
	}
	return latest
}

// DisplayBreach renders an exact amount literal compared against limit for a
// person; see DisplayBreachRat. A literal that does not parse is returned
// unchanged.
func DisplayBreach(amount, limit string) string {
	rat, ok := ParseAmount(amount)
	if !ok {
		return amount
	}
	return DisplayBreachRat(rat, limit)
}

// DisplayBreachRat renders an exact amount compared against limit for a
// person: four decimals half away from zero, except that an amount over the
// limit whose rounding would read at or under it rounds up instead, so a
// printed breach is always visible. It formats from the rational itself, so a
// mean whose fraction is too long to print as a literal still reads as money.
func DisplayBreachRat(amount *big.Rat, limit string) string {
	shown := roundUSD(amount, false)
	if !ExceedsRat(amount, limit) || Exceeds(shown, limit) {
		return shown
	}
	return roundUSD(amount, true)
}

// ExceedsRat compares an exact amount with the decimal literal the operator
// provided, as Exceeds does.
func ExceedsRat(amount *big.Rat, limit string) bool {
	l, ok := new(big.Rat).SetString(limit)
	return amount != nil && ok && amount.Sign() >= 0 && l.Sign() >= 0 && amount.Cmp(l) > 0
}
