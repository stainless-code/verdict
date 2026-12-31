package reportcore

import (
	"context"
	"math/big"
	"strconv"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/monthspend"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
)

const mtdFloatBits = 64

func monthToDate(ctx context.Context, st *state) *core.ReportMTD {
	if !hasMonthlyCap(st) {
		return nil
	}
	sums, bad := monthSums(ctx, st)
	for _, err := range bad {
		st.warn("month-to-date spend is incomplete: " + err.Error())
	}
	mtd := buildMTD(st, sums.All)
	if monthspend.Base(st.req.Runtime) == "" {
		mtd.RemainingUSD = remainingUSD(mtd.MonthlyCapUSD, sums.All)
	} else {
		mtd.RepositoryUSD = usdOf(sums.Here)
		mtd.RemainingUSD = lower(remainingUSD(mtd.MonthlyPersonalCap, sums.All), remainingUSD(mtd.MonthlyRepoCap, sums.Here))
	}
	if len(bad) > 0 {
		mtd.RemainingUSD = nil
	}
	setHeld(mtd, sums)
	return mtd
}

// setHeld takes what is only held out of what is known to have been spent.
func setHeld(mtd *core.ReportMTD, sums *monthspend.Sums) {
	held := spend.OpenSum(sums.HeldAll)
	if held.Sign() == 0 {
		return
	}
	usd, _ := held.Float64()
	mtd.HeldUSD = &usd
	mtd.KnownUSD = without(sums.All, held)
	if mtd.RepositoryUSD != nil {
		mtd.RepositoryUSD = without(sums.Here, spend.OpenSum(sums.HeldHere))
	}
}

func without(sum spend.MTD, held *big.Rat) *float64 {
	known, ok := spend.ParseAmount(sum.KnownUSD)
	if !ok {
		return nil
	}
	usd, _ := new(big.Rat).Sub(known, held).Float64()
	return &usd
}

// monthSums are the sums that run holds the limits against, read and not
// written.
func monthSums(ctx context.Context, st *state) (*monthspend.Sums, []error) {
	now, root := parseNow(st.now), st.req.RepoRootPath()
	if monthspend.Base(st.req.Runtime) == "" {
		agg := spend.AggregateMTD(readcommon.StateDir(root), now)
		return &monthspend.Sums{All: agg, Here: agg}, agg.Unreadable
	}
	place := monthspend.At(ctx, st.req.Runtime, nil, root, now)
	entries, bad := spend.MonthNow(place.Base, place.Month, place.Repository, place.StateDirs)
	if place.Unlisted != nil {
		bad = append(bad, place.Unlisted)
	}
	return place.Sum(entries, spend.Asking{At: now}), bad
}

func lower(a, b *float64) *float64 {
	if a == nil || b != nil && *b < *a {
		return b
	}
	return a
}

func usdOf(sum spend.MTD) *float64 {
	usd, err := strconv.ParseFloat(sum.KnownUSD, mtdFloatBits)
	if err != nil {
		return nil
	}
	return &usd
}

func hasMonthlyCap(st *state) bool {
	if st.policy == nil || st.policy.Resolved == nil {
		return false
	}
	sv := st.policy.Resolved.Spend
	return sv.MonthlyBudgetUSD != nil || sv.MonthlyRepoCap != nil || sv.MonthlyPersonalCap != nil
}

func parseNow(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Now()
	}
	return t
}

func buildMTD(st *state, agg spend.MTD) *core.ReportMTD {
	sv := st.policy.Resolved.Spend
	mtd := &core.ReportMTD{Month: agg.Month, KnownUSD: usdOf(agg), KnownCount: agg.KnownCount, UnknownCount: agg.UnknownCount}
	if sv.MonthlyBudgetUSD != nil {
		mtd.MonthlyCapUSD = sv.MonthlyBudgetUSD
	}
	if sv.MonthlyRepoCap != nil {
		mtd.MonthlyRepoCap = sv.MonthlyRepoCap
	}
	if sv.MonthlyPersonalCap != nil {
		mtd.MonthlyPersonalCap = sv.MonthlyPersonalCap
	}
	return mtd
}

func remainingUSD(ceiling *float64, agg spend.MTD) *float64 {
	if ceiling == nil {
		return nil
	}
	if agg.KnownUSD == "" {
		if agg.UnknownCount > 0 {
			return nil
		}
		rem := *ceiling
		return &rem
	}
	capRat, okCap := new(big.Rat).SetString(strconv.FormatFloat(*ceiling, 'f', -1, mtdFloatBits))
	knownRat, okKnown := new(big.Rat).SetString(agg.KnownUSD)
	if !okCap || !okKnown {
		return nil
	}
	rem := new(big.Rat).Sub(capRat, knownRat)
	if rem.Sign() < 0 {
		rem.SetInt64(0)
	}
	remF, _ := rem.Float64()
	return &remF
}
