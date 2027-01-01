package backtest

import (
	"math/big"
	"os"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
)

const costIncomplete = "the cost of review %d is incomplete: a launch did not say what it cost, so it was more"

// paid is what reviews cost as far as anybody knows.
type paid struct {
	usd *float64 // nil where nobody said
	// atLeast is true where a launch did not say what it cost, so that it was more.
	atLeast bool
}

// and is what p and q cost together.
func (p paid) and(q paid) paid {
	sum := paid{usd: p.usd, atLeast: p.atLeast || q.atLeast}
	switch {
	case q.usd == nil:
	case p.usd == nil:
		sum.usd = q.usd
	default:
		both := readcommon.Round4(*p.usd + *q.usd)
		sum.usd = &both
	}
	return sum
}

// orMore is what the bundle shows where that is more than p, which a row says.
// It is nil where there is none.
func (p paid) orMore(bundle *bundleSpend) paid {
	if bundle == nil {
		return p
	}
	shown := bundle.all
	if shown.usd != nil && (p.usd == nil || *shown.usd > *p.usd) {
		return shown
	}
	// An agent that only ever estimates leaves no receipt with a price.
	p.atLeast = p.atLeast || shown.atLeast && (p.usd == nil || bundle.measured.Rows > 0)
	return p
}

// bundleSpend is what a bundle shows of its cost at a moment. The receipts that
// verdict writes only ever become more. The agent's own estimate does not: the
// next try overwrites it, leaves it, or has it moved away. So what a try cost
// is not the difference of two sums.
type bundleSpend struct { //nolint:govet // what it shows, then what that rests on
	all          paid // over all its launches
	measured     spend.Measured
	receipts     int
	estimate     *float64
	estimateFile os.FileInfo
	unreadable   []error
}

func readBundleSpend(dir string) *bundleSpend {
	total := spend.BundleTotal(dir)
	ledger, _ := spend.ReadLedger(dir) //nolint:errcheck // total names what cannot be read
	shown := &bundleSpend{
		all:      paid{atLeast: total.UnknownCount > 0 || len(total.Unreadable) > 0},
		measured: spend.MeasuredSpend(dir), receipts: len(ledger), unreadable: total.Unreadable,
	}
	shown.estimate = selfReported(dir)
	if info, err := os.Lstat(filepath.Join(dir, readcommon.CostFile)); err == nil {
		shown.estimateFile = info
	}
	if shown.all.usd = dollars(total.KnownUSD); shown.all.usd == nil {
		shown.all.usd = shown.estimate
	}
	return shown
}

// since is what was paid between before and now: what the new receipts say, or
// else a new estimate of the agent's own.
func (now *bundleSpend) since(before *bundleSpend) paid {
	switch {
	case now.measured.Rows > before.measured.Rows:
		return paid{
			usd:     dollars(difference(now.measured.USD, before.measured.USD)),
			atLeast: now.measured.Partial > before.measured.Partial || len(now.unreadable) > 0,
		}
	case now.estimate != nil && !now.sameEstimate(before):
		return paid{usd: now.estimate, atLeast: len(now.unreadable) > 0}
	}
	return paid{atLeast: now.receipts > before.receipts || len(now.unreadable) > 0}
}

func (now *bundleSpend) sameEstimate(before *bundleSpend) bool {
	a, b := now.estimateFile, before.estimateFile
	return a != nil && b != nil && os.SameFile(a, b) && a.ModTime().Equal(b.ModTime()) && a.Size() == b.Size()
}

func difference(now, before string) string {
	all, ok := spend.ParseAmount(now)
	if !ok {
		return ""
	}
	if earlier, ok := spend.ParseAmount(before); ok {
		all = new(big.Rat).Sub(all, earlier)
	}
	return spend.FormatRat(all)
}

func dollars(amount string) *float64 {
	rat, ok := spend.ParseAmount(amount)
	if !ok {
		return nil
	}
	usd, _ := rat.Float64()
	return &usd
}

// selfReported is the agent's own estimate.
func selfReported(dir string) *float64 {
	cost := readcommon.CostRollup(dir).Cost
	if cost == nil {
		return nil
	}
	raw, _ := cost.Get("est_usd")
	usd, ok := readcommon.NumVal(raw)
	if !ok {
		return nil
	}
	return &usd
}
