package run

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/monthspend"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
)

// month is what this month's reviews cost. alone is true where only this
// checkout's own receipts are known.
type month struct {
	*monthspend.Sums

	alone bool
}

// monthlyLimit is one of the two limits, with what counts toward it.
type monthlyLimit struct {
	usd   string
	scope string
	raise string
	spent spend.MTD
}

const shownRepositories = 3

// limits are the monthly limits that apply, your own first.
func (m *month) limits(policy spend.Policy) []*monthlyLimit {
	yours, repository := "all your repositories on this computer"+m.mostOfIt(), "this repository, for you on this computer"
	if m.alone {
		yours, repository = "this checkout", "this checkout"
	}
	own := &monthlyLimit{usd: policy.MonthlyCap, scope: yours, raise: raiseOwn, spent: m.All}
	if policy.Monthly == nil || *policy.Monthly == (spend.MonthlyLimits{}) {
		return []*monthlyLimit{own}
	}
	own.usd = policy.Monthly.Yours
	both := []*monthlyLimit{own, {usd: policy.Monthly.Repository, scope: repository, raise: raiseRepository, spent: m.Here}}
	return slices.DeleteFunc(both, func(l *monthlyLimit) bool { return l.usd == "" })
}

func (m *month) mostOfIt() string {
	if len(m.Most) < 2 {
		return ""
	}
	most := make([]string, 0, shownRepositories)
	for i := range m.Most[:min(len(m.Most), shownRepositories)] {
		most = append(most, m.Most[i].Repository+" $"+spend.DisplayUSD(m.Most[i].USD))
	}
	return ", most of it in " + strings.Join(most, ", ")
}

// monthPlace is where this repository's receipts go for the month, nil for a
// user without a home folder.
func (st *state) monthPlace(ctx context.Context) *monthspend.Place {
	if monthspend.Base(st.req.Runtime) == "" {
		return nil
	}
	if st.place == nil {
		st.place = monthspend.At(ctx, st.req.Runtime, st.req.Environ, st.req.RepoRootPath(), st.now())
	}
	return st.place
}

// monthSoFar takes the receipts of this repository over into the user's file
// for the month and adds that up. Without a home folder there is no such file,
// and only what this checkout recorded counts. The caller holds the lock.
func (st *state) monthSoFar(ctx context.Context) (*month, *core.RefusalError) {
	place := st.monthPlace(ctx)
	if place == nil {
		mtd := spend.AggregateMTD(readcommon.StateDir(st.req.RepoRootPath()), st.now())
		return &month{Sums: &monthspend.Sums{All: mtd, Here: mtd}, alone: true}, unreadableSpend(mtd.Unreadable...)
	}
	if place.Unlisted != nil {
		st.warn("git cannot list the worktrees of this repository, so what was reviewed in the others may be missing from " +
			"this month's sum")
	}
	earlier, bad, err := spend.TakeOver(place.Base, place.Month, place.Repository, place.StateDirs)
	if ref := unreadableSpend(append(bad, err)...); ref != nil {
		return nil, ref
	}
	if earlier != "" {
		st.warn(core.Msgf("$%s from earlier runs in %s now counts toward your monthly limit too",
			spend.DisplayUSD(earlier), place.Repository))
	}
	entries, err := spend.ReadMonth(place.Base, place.Month)
	if ref := unreadableSpend(err); ref != nil {
		return nil, ref
	}
	return &month{Sums: place.Sum(entries, spend.Asking{Own: receiptIDPrefix + st.receiptID, At: st.now()})}, nil
}

// monthHold is what a run about to start keeps free in the month until its cost
// is known.
type monthHold struct {
	id         string
	projection spend.Projection
	rounds     int
}

// withinMonth lets a run start that a monthly limit holds. While no other run
// can look at the sums, it is checked against them, what it will likely cost is
// held, and record writes its receipt.
func (st *state) withinMonth(ctx context.Context, policy spend.Policy, hold *monthHold, record func() *core.RefusalError) *core.RefusalError {
	unlock, err := st.acquireMonthlyLock(ctx)
	if err != nil {
		return unreadableSpend(err)
	}
	defer unlock()
	if ref := st.authorizeMonthlyCap(ctx, hold.projection, policy); ref != nil {
		return ref
	}
	if ref := st.reserveMonth(ctx, hold); ref != nil {
		return ref
	}
	ref := record()
	if place := st.monthPlace(ctx); ref != nil && place != nil {
		ref = cmp.Or(ref, unreadableSpend(spend.AddToMonth(place.Base, place.Month, []spend.Entry{{ID: hold.id, Superseded: true}})))
	}
	return ref
}

// reserveMonth tells the user's other runs what this one will likely cost while
// it is at work: its projection, its own limit, or what runs in this repository
// usually cost. The caller holds the lock.
func (st *state) reserveMonth(ctx context.Context, hold *monthHold) *core.RefusalError {
	place, now := st.monthPlace(ctx), st.now()
	if place == nil {
		return nil
	}
	entries, err := spend.ReadMonth(place.Base, place.Month)
	if err != nil {
		return unreadableSpend(err)
	}
	likely := cmp.Or(projectedString(hold.projection), st.req.MaxCostUSD, spend.UsualCost(entries, place.Repository))
	if likely == "" {
		return nil
	}
	held := spend.Entry{
		ID: hold.id, At: core.NowUTC(now), Repository: place.Repository, Reserved: json.Number(likely),
		Until: now.Add(st.longest(hold.rounds)).UTC().Format(time.RFC3339),
	}
	return unreadableSpend(spend.AddToMonth(place.Base, place.Month, []spend.Entry{held}))
}

const (
	receiptIDPrefix = "invocation:"
	spawnIDPrefix   = "execution:"
)

// longest is how long this run can be at work: each round and its second
// launch up to the watchdog, and with two reviewers their checks after that.
func (st *state) longest(rounds int) time.Duration {
	seconds, err := strconv.Atoi(cmp.Or(st.req.TimeoutRaw, DefaultTimeoutS))
	if err != nil {
		seconds = 0
	}
	const launchesEach = 2
	return time.Duration(seconds*max(rounds, 1)*launchesEach*st.finders()) * time.Second
}

// keepMonth writes down what this run cost where the user's other repositories
// find it, with and without a limit: one that is set later counts it too.
func (st *state) keepMonth(ctx context.Context) {
	if st.req.SpendReceipt && st.meter.launched() {
		st.takeOverMonth(ctx)
	}
}

// takeOverMonth never fails a run: what it cannot write now, the next run in
// this repository takes over.
func (st *state) takeOverMonth(ctx context.Context) {
	place := st.monthPlace(ctx)
	if place == nil {
		return
	}
	unlock, err := st.acquireMonthlyLock(ctx)
	if err == nil {
		defer unlock()
		var bad []error
		_, bad, err = spend.TakeOver(place.Base, place.Month, place.Repository, place.StateDirs)
		err = errors.Join(append(bad, err)...)
	}
	if err != nil {
		st.warn("this changes nothing in your review, but the sum of the month lacks what it cost until verdict runs in " +
			"this repository again: " + strings.ReplaceAll(err.Error(), "\n", "; "))
	}
}

// unreadableSpend refuses a run whose limit cannot be checked, or not be kept
// for the runs after it.
func unreadableSpend(errs ...error) *core.RefusalError {
	bad := slices.DeleteFunc(slices.Clone(errs), func(err error) bool { return err == nil })
	switch {
	case len(bad) == 0:
		return nil
	case spend.OnlyWriting(bad[0]):
		return &core.RefusalError{Code: readcommon.CodeSpendUnreadable, Message: core.Msgf("cannot keep your monthly limit: %v", bad[0])}
	}
	return readcommon.SpendUnreadable(bad...)
}
