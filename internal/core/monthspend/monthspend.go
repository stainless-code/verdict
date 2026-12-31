// Package monthspend finds what a user's reviews cost in a month: in all
// repositories on this computer, and in the one at hand.
package monthspend

import (
	"context"
	"slices"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/journal"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/secretfiles"
	"github.com/stainless-code/verdict/internal/spend"
)

// Base is the user's state folder, "" for one without a home.
func Base(rt *core.Runtime) string {
	if rt == nil {
		return ""
	}
	return journal.StateDir(rt.Env)
}

// Place is where the receipts of one repository are, and go to.
type Place struct {
	// Unlisted is why the other worktrees are missing from StateDirs, nil when
	// they are not.
	Unlisted   error
	Base       string
	Month      string
	Repository string
	StateDirs  []string
}

// At finds the place for the repository in root. Base must not be "".
func At(ctx context.Context, rt *core.Runtime, environ []string, root string, now time.Time) *Place {
	trees, err := secretfiles.Worktrees(ctx, secretfiles.GitBy(rt.Commander, environ), root)
	place := &Place{
		Unlisted: err, Base: Base(rt), Month: spend.MonthFor(now), Repository: core.RepositoryName(ctx, rt.Commander, root),
	}
	for _, tree := range trees {
		place.StateDirs = append(place.StateDirs, readcommon.StateDir(tree))
	}
	return place
}

// Sums are the costs of a month: of all repositories, of the one at hand, and
// of each, the most expensive first.
type Sums struct {
	Most []spend.RepositorySum
	// HeldAll and HeldHere are what the sums hold for runs that are not settled.
	HeldAll, HeldHere []spend.Entry

	All, Here spend.MTD
}

// Sum adds up entries for whoever asks.
func (p *Place) Sum(entries []spend.Entry, who spend.Asking) *Sums {
	total, repositories := spend.SumMonth(entries, who)
	sums := &Sums{All: total.MTD(p.Month), Here: spend.MTD{Month: p.Month, KnownUSD: "0"}, Most: repositories, HeldAll: total.Held}
	if i := slices.IndexFunc(repositories, func(r spend.RepositorySum) bool { return r.Repository == p.Repository }); i >= 0 {
		sums.Here, sums.HeldHere = repositories[i].MTD(p.Month), repositories[i].Held
	}
	return sums
}
