package run

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/journal"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/secretfiles"
	"github.com/stainless-code/verdict/internal/spend"
)

// month is what this month's reviews cost: those of all repositories that this
// user reviewed on this computer, and those of the one under review.
type month struct {
	most      []spend.RepositorySum
	all, here spend.MTD
	// alone is true where only this checkout's own receipts are known.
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
	own := &monthlyLimit{usd: policy.MonthlyCap, scope: yours, raise: raiseOwn, spent: m.all}
	if policy.Monthly == nil || *policy.Monthly == (spend.MonthlyLimits{}) {
		return []*monthlyLimit{own}
	}
	own.usd = policy.Monthly.Yours
	both := []*monthlyLimit{own, {usd: policy.Monthly.Repository, scope: repository, raise: raiseRepository, spent: m.here}}
	return slices.DeleteFunc(both, func(l *monthlyLimit) bool { return l.usd == "" })
}

func (m *month) mostOfIt() string {
	if len(m.most) < 2 {
		return ""
	}
	most := make([]string, 0, shownRepositories)
	for i := range m.most[:min(len(m.most), shownRepositories)] {
		most = append(most, m.most[i].Repository+" $"+spend.DisplayUSD(m.most[i].USD))
	}
	return ", most of it in " + strings.Join(most, ", ")
}

// monthBase is the user's state folder, "" for one without a home.
func (st *state) monthBase() string {
	if st.req.Runtime == nil {
		return ""
	}
	return journal.StateDir(st.req.Env)
}

// monthSoFar takes the receipts of this repository over into the user's file
// for the month and adds that up. Without a home folder there is no such file,
// and only what this checkout recorded counts. The caller holds the lock.
func (st *state) monthSoFar(ctx context.Context) (*month, *core.RefusalError) {
	root, now := st.req.RepoRootPath(), st.now()
	base := st.monthBase()
	if base == "" {
		mtd := spend.AggregateMTD(readcommon.StateDir(root), now)
		return &month{all: mtd, here: mtd, alone: true}, unreadableSpend(mtd.Unreadable)
	}
	name := core.RepositoryName(ctx, st.req.Commander, root)
	of := spend.MonthFor(now)
	earlier, bad, err := spend.TakeOver(base, of, name, st.stateDirs(ctx, root))
	if err != nil {
		bad = append(bad, err)
	}
	if ref := unreadableSpend(bad); ref != nil {
		return nil, ref
	}
	if earlier != "" {
		st.warn(core.Msgf("$%s from earlier runs in %s now counts toward your monthly limit too", spend.DisplayUSD(earlier), name))
	}
	entries, err := spend.ReadMonth(base, of)
	if err != nil {
		return nil, unreadableSpend([]error{err})
	}
	return sumMonth(entries, spend.Asking{Own: receiptIDPrefix + st.receiptID, At: now}, name), nil
}

func sumMonth(entries []spend.Entry, who spend.Asking, name string) *month {
	of := spend.MonthFor(who.At)
	total, repositories := spend.SumMonth(entries, who)
	sums := &month{all: total.MTD(of), here: spend.MTD{Month: of}, most: repositories}
	if i := slices.IndexFunc(repositories, func(r spend.RepositorySum) bool { return r.Repository == name }); i >= 0 {
		sums.here = repositories[i].MTD(of)
	}
	return sums
}

// reserveMonth tells the user's other runs what this one will likely cost while
// it is at work: its projection, its own limit, or what runs in this repository
// usually cost. The caller holds the lock.
func (st *state) reserveMonth(ctx context.Context, id string, projection spend.Projection, rounds int) *core.RefusalError {
	base, now := st.monthBase(), st.now()
	if base == "" {
		return nil
	}
	of, name := spend.MonthFor(now), core.RepositoryName(ctx, st.req.Commander, st.req.RepoRootPath())
	entries, err := spend.ReadMonth(base, of)
	if err != nil {
		return unreadableSpend([]error{err})
	}
	likely := cmp.Or(projectedString(projection), st.req.MaxCostUSD, spend.UsualCost(entries, name))
	if likely == "" {
		return nil
	}
	held := spend.Entry{
		ID: id, At: core.NowUTC(now), Repository: name, Reserved: json.Number(likely),
		Until: now.Add(st.longest(rounds)).UTC().Format(time.RFC3339),
	}
	if err := spend.AddToMonth(base, of, []spend.Entry{held}); err != nil {
		return unreadableSpend([]error{err})
	}
	return nil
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

func (st *state) takeOverMonth(ctx context.Context) {
	base := st.monthBase()
	if base == "" {
		return
	}
	unlock, ref := st.acquireMonthlyLock(ctx)
	if ref == nil {
		defer unlock()
		root := st.req.RepoRootPath()
		name := core.RepositoryName(ctx, st.req.Commander, root)
		_, bad, err := spend.TakeOver(base, spend.MonthFor(st.now()), name, st.stateDirs(ctx, root))
		if err != nil {
			bad = append(bad, err)
		}
		ref = unreadableSpend(bad)
	}
	if ref != nil {
		st.warn(core.Msgf("what this review cost is not in the sum of the month: %s", core.Trusted(ref.Message)))
	}
}

func unreadableSpend(bad []error) *core.RefusalError {
	if len(bad) == 0 {
		return nil
	}
	return readcommon.SpendUnreadable(bad...)
}

// stateDirs are the review folders of every worktree of the repository.
func (st *state) stateDirs(ctx context.Context, root string) []string {
	trees, err := secretfiles.Worktrees(ctx, secretfiles.GitBy(st.req.Commander, st.req.Environ), root)
	if err != nil {
		st.warn("git cannot list the worktrees of this repository, so what was reviewed in the others may be missing from this month's sum")
	}
	dirs := make([]string, 0, len(trees)+1)
	for _, tree := range trees {
		dirs = append(dirs, readcommon.StateDir(tree))
	}
	return dirs
}
