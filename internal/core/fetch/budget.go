package fetchcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
	"github.com/stainless-code/verdict/internal/storelock"
	"github.com/stainless-code/verdict/internal/storepath"
)

const floatBitSize = 64

const codeBudgetExceeded = "budget-exceeded"

const codeSpendCapped = "spend-capped"

type budgetState struct {
	estimateJSON  any
	budgetJSON    any
	groupSpend    *groupSpendState
	budgetUSD     string
	budgetSrc     string
	estTier       string
	estUSD        string
	estExact      *big.Rat
	estLowerBound *big.Rat
	estBasis      string
	estHarness    []string
	estRuns       int
	measuredRuns  int
	tierRuns      int
	hasBudget     bool
	receiptNeeded bool
}

func resolveBudget(_ *session, res *config.Resolved) budgetState {
	var st budgetState
	if res == nil || res.Defaults.Values.BudgetUSD == nil {
		return st
	}
	display := res.Defaults.Values.BudgetDisplay
	if display == "" {
		display = strconv.FormatFloat(*res.Defaults.Values.BudgetUSD, 'f', -1, floatBitSize)
	}
	st.budgetUSD, st.budgetSrc, st.hasBudget = display,
		res.Defaults.Origins["budget_usd"].Source, true
	return st
}

func budgetGate(r *session, st *budgetState, res *config.Resolved, consent bool) error {
	if ref := refuseUnsupportedCap(res); ref != nil {
		return ref
	}
	if hasPlanGroups(res) {
		return gateGroupedSpend(r, st, res, consent)
	}
	return gateWholeRunBudget(r, st, res, consent)
}

func gateWholeRunBudget(r *session, st *budgetState, res *config.Resolved, consent bool) error {
	if !estimationRequired(st, res) {
		return nil
	}
	if err := costEstimate(r, st, res); err != nil {
		return err
	}
	recordEstimate(st, consent)
	if err := gateHistoricalLowerBound(st, res, consent); err != nil {
		return err
	}
	if st.estUSD == "" {
		return gateUnknownEstimate(r, st, res, consent)
	}
	if ref := gatePersonalCeiling(st, res); ref != nil {
		if !consent {
			return ref
		}
		st.receiptNeeded = true
	}
	return gateOrdinaryBudget(st, consent)
}

func gateHistoricalLowerBound(st *budgetState, res *config.Resolved, consent bool) error {
	if st.estLowerBound == nil {
		return nil
	}
	code, limit := lowerBoundBreach(st, res)
	if code == "" {
		return nil
	}
	if consent {
		st.receiptNeeded = true
		return nil
	}
	return &core.RefusalError{Code: code, Message: core.Msgf(
		"known subtotal of comparable %s runs averages at least $%s and exceeds a spend guard — consent required",
		st.estTier, spend.DisplayBreachRat(st.estLowerBound, limit))}
}

func lowerBoundBreach(st *budgetState, res *config.Resolved) (code, limit string) {
	if res != nil && res.Spend.PersonalLimit != nil {
		personal := strconv.FormatFloat(*res.Spend.PersonalLimit, 'f', -1, floatBitSize)
		if spend.ExceedsRat(st.estLowerBound, personal) {
			return codeSpendCapped, personal
		}
	}
	if spend.ExceedsRat(st.estLowerBound, st.budgetUSD) {
		return codeBudgetExceeded, st.budgetUSD
	}
	return "", ""
}

func hasPlanGroups(res *config.Resolved) bool {
	return res != nil && len(res.Plan.Groups) > 0
}

func recordEstimate(st *budgetState, consent bool) {
	if st.hasBudget {
		st.budgetJSON = jq.NewObj("usd", jsonNumber(st.budgetUSD), keySource, st.budgetSrc, "consented", consent)
	}
	tierVal := any(nil)
	if st.estTier != "" {
		tierVal = st.estTier
	}
	st.estimateJSON = estimateObject(st, tierVal)
}

func gateOrdinaryBudget(st *budgetState, consent bool) error {
	if !st.hasBudget || !spend.ExceedsRat(st.estExact, st.budgetUSD) {
		return nil
	}
	if consent {
		st.receiptNeeded = true
		return nil
	}
	return budgetExceeded(st)
}

func estimationRequired(st *budgetState, res *config.Resolved) bool {
	if st.hasBudget || (res != nil && res.Spend.PersonalLimit != nil) {
		return true
	}
	if res != nil && res.Spend.RequireKnownEstimate {
		return true
	}
	_, explicit := requestedEstimateTier(res)
	return explicit
}

func refuseUnsupportedCap(res *config.Resolved) *core.RefusalError {
	if res == nil || !res.Spend.EnforceCap {
		return nil
	}
	return &core.RefusalError{Code: "unsupported-cap", Message: "spend.enforce_cap requests a hard-cap " +
		"model this build does not implement — remove it from the operator settings; budget, force, " +
		"and consent cannot authorize a cap that is unsupported"}
}

func budgetExceeded(st *budgetState) error {
	return &core.RefusalError{Code: codeBudgetExceeded, Message: core.Msgf(
		"projected %s run ~$%s%s exceeds budget $%s (%s) from %d comparable run(s) — consent required before this run starts",
		st.estTier, spend.DisplayBreachRat(st.estExact, st.budgetUSD), st.basisNote(), st.budgetUSD, st.budgetSrc, st.estRuns)}
}

func gatePersonalCeiling(st *budgetState, res *config.Resolved) error {
	if res == nil || res.Spend.PersonalLimit == nil || st.estUSD == "" {
		return nil
	}
	limit := strconv.FormatFloat(*res.Spend.PersonalLimit, 'f', -1, floatBitSize)
	if spend.ExceedsRat(st.estExact, limit) {
		return personalCeilingError(st, limit)
	}
	return nil
}

func personalCeilingError(st *budgetState, limit string) error {
	return &core.RefusalError{Code: codeSpendCapped, Message: core.Msgf(
		"projected %s run ~$%s%s exceeds the personal spend ceiling $%s (spend.budget_usd in the operator settings) from %d "+
			"comparable run(s) — consent before this run starts, or raise the ceiling in settings and "+
			"narrow the run",
		st.estTier, spend.DisplayBreachRat(st.estExact, limit), st.basisNote(), limit, st.estRuns)}
}

func gateUnknownEstimate(r *session, st *budgetState, res *config.Resolved, consent bool) error {
	if res != nil && spend.Authorize(spend.Projection{}, spend.Policy{RequireKnown: res.Spend.RequireKnownEstimate}, consent).Code != "" {
		return &core.RefusalError{Code: "budget-unknown", Message: core.Msgf("%s", unknownEstimateMessage(st))}
	}
	if consent {
		st.receiptNeeded = true
		fmt.Fprintln(r.Human, consentedBlindReceipt(st))
	}
	return nil
}

func unknownEstimateMessage(st *budgetState) string {
	msg := "no usable cost projection, and the operator settings require a known estimate — " +
		"consent before this blind run starts"
	if st.hasBudget {
		return msg + fmt.Sprintf(" (budget $%s from %s)", st.budgetUSD, st.budgetSrc)
	}
	return msg
}

func consentedBlindReceipt(st *budgetState) string {
	if st.hasBudget {
		return "» receipt: consented blind run (no usable cost projection) — recorded alongside the budget ledger"
	}
	return "» receipt: consented blind run (no usable cost projection) — recorded against the " +
		"require-known spend policy; no USD ceiling is set"
}

func estimateObject(st *budgetState, tierVal any) *jq.Obj {
	o := jq.NewObj("tier", tierVal, "projected_usd", jsonFloat(st.estUSD), "comparable_runs", st.estRuns)
	if st.measuredRuns == 0 {
		return o
	}
	o.Set("basis", st.estBasis)
	if len(st.estHarness) > 0 {
		o.Set("harness", st.estHarness)
	}
	o.Set("measured_runs", st.measuredRuns)
	return o
}

func (st *budgetState) basisNote() string {
	switch {
	case st.measuredRuns == 0:
		return ""
	case st.estBasis == "measured":
		return fmt.Sprintf(" [measured from %d harness session(s)]", st.measuredRuns)
	default:
		return fmt.Sprintf(" [partly measured: %d harness session(s)]", st.measuredRuns)
	}
}

func costEstimate(r *session, st *budgetState, res *config.Resolved) error {
	st.estUSD, st.estExact, st.estLowerBound, st.estRuns, st.estTier, st.tierRuns = "", nil, nil, 0, "", 0
	usage, err := measuredUsage(r)
	if err != nil {
		return err
	}
	recs := estimateRecs(r, usage)
	if len(recs) == 0 {
		reportNoHistory(r)
		return nil
	}
	want, explicit := requestedEstimateTier(res)
	tier, tierRuns, stat, ok := pickEstimateTier(recs, want, explicit)
	st.estRuns = len(recs)
	if !ok {
		st.estRuns = 0
		reportNoHistory(r)
		return nil
	}
	st.estTier, st.tierRuns = tier, tierRuns
	st.recordBasis(&stat)
	st.estLowerBound = stat.lowerBound
	if stat.mean == "" {
		reportUnknownProjection(r, st, tier, tierRuns)
		return nil
	}
	st.estUSD, st.estExact = stat.mean, stat.exact
	fmt.Fprintln(r.Human, core.Msgf("%s%s", estimateLine(st, tier), st.basisNote()))
	return nil
}

func reportNoHistory(r *session) {
	fmt.Fprintln(r.Human,
		"» estimate: no comparable past runs — cost unknown (no usable .verdict/state/*/cost.json records yet)")
}

func reportUnknownProjection(r *session, st *budgetState, tier string, tierRuns int) {
	line := core.Msgf("» estimate: tier %s from %d comparable run(s) — projected cost unknown (none reported est_usd)",
		tier, tierRuns)
	if st.hasBudget {
		line += core.Msgf("; budget $%s (%s) unenforced on unknown", st.budgetUSD, st.budgetSrc)
	}
	fmt.Fprintln(r.Human, line)
}

func estimateLine(st *budgetState, tier string) string {
	shown := st.estUSD
	if st.hasBudget {
		shown = spend.DisplayBreachRat(st.estExact, st.budgetUSD)
	}
	line := core.Msgf("» estimate: tier %s ~$%s/run from %d comparable run(s)", tier, shown, st.estRuns)
	if !st.hasBudget {
		return line
	}
	if spend.ExceedsRat(st.estExact, st.budgetUSD) {
		return line + core.Msgf(" — OVER budget $%s (%s)", st.budgetUSD, st.budgetSrc)
	}
	return line + core.Msgf(" — within budget $%s (%s)", st.budgetUSD, st.budgetSrc)
}

func (st *budgetState) recordBasis(stat *tierStat) {
	if stat.measured == 0 {
		return
	}
	st.measuredRuns = stat.measured
	st.estHarness = stat.harness
	if stat.priced > 0 && stat.measured == stat.priced {
		st.estBasis = "measured"
		return
	}
	st.estBasis = "mixed"
}

type costRec struct {
	measured    *big.Rat
	subtotal    *big.Rat
	tier        string
	usageSource string
	usd         string
	has         bool
}

func readCostRecs(path string) ([]costRec, []costIdent, bool) {
	raw, err := noblock.ReadFile(path)
	if err != nil {
		return nil, nil, false
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return nil, nil, false
	}
	var items []any
	if arr, ok := doc.([]any); ok {
		items = arr
	} else {
		items = []any{doc}
	}
	out := make([]costRec, 0, len(items))
	idents := make([]costIdent, 0, len(items))
	for _, it := range items {
		out = append(out, costRecord(it))
		m, _ := jq.AsMap(it)
		idents = append(idents, costIdent{at: m["at"], execution: jq.StrOf(m["execution_id"])})
	}
	return out, idents, true
}

func costRecord(it any) costRec {
	m, _ := jq.AsMap(it)
	tier := tierStandard
	var effort any
	if m != nil {
		effort = m["effort"]
	}
	if s, ok := effort.(string); ok {
		switch strings.ToLower(s) {
		case "cheap", tierStandard, "deep":
			tier = strings.ToLower(s)
		}
	}
	return priceCostRecord(costRec{tier: tier}, m)
}

func priceCostRecord(rec costRec, m map[string]any) costRec {
	if projection, present, valid := spend.RecordProjection(m); present {
		if !valid {
			return rec
		}
		if projection.KnownSubtotal != nil {
			rec.subtotal, _ = spend.ParseAmount(strconv.FormatFloat(*projection.KnownSubtotal, 'f', -1, floatBitSize))
		}
		if projection.Total != nil {
			rec.usd = strconv.FormatFloat(*projection.Total, 'f', -1, floatBitSize)
			rec.has = true
		}
		return rec
	}
	rec.usd, rec.has = estNumber(m["est_usd"])
	return rec
}

func estNumber(v any) (string, bool) {
	switch t := v.(type) {
	case jq.Number:
		return t.String(), true
	case json.Number:
		return t.String(), true
	case float64:
		return jq.Compact(t), true
	case int:
		return strconv.Itoa(t), true
	default:
		return "", false
	}
}

type tierStat struct {
	exact      *big.Rat
	lowerBound *big.Rat
	subtotal   *big.Rat
	mean       string
	harness    []string
	meanVal    float64
	runs       int
	priced     int
	measured   int
}

func requestedEstimateTier(res *config.Resolved) (string, bool) {
	if res == nil {
		return "", false
	}
	origin, ok := res.Defaults.Origins["effort"]
	if !ok || origin.Layer == config.LayerBuiltIn {
		return "", false
	}
	return res.Defaults.Values.Effort, true
}

func pickEstimateTier(recs []costRec, want string, explicit bool) (tier string, tierRuns int, stat tierStat, ok bool) {
	if len(recs) == 0 {
		return "", 0, tierStat{}, false
	}
	if explicit {
		stat = tierStats(recs, want)
		return want, stat.runs, stat, stat.runs > 0
	}
	best := [2]float64{-1, -1}
	for _, t := range []string{"deep", tierStandard, "cheap"} {
		s := tierStats(recs, t)
		if float64(s.runs) > best[0] || (float64(s.runs) == best[0] && s.meanVal > best[1]) {
			best = [2]float64{float64(s.runs), s.meanVal}
			tier, tierRuns, stat, ok = t, s.runs, s, true
		}
	}
	return tier, tierRuns, stat, ok
}

func tierStats(recs []costRec, t string) tierStat {
	st := tierStat{exact: new(big.Rat), subtotal: new(big.Rat)}
	var sum float64
	for _, r := range recs {
		if r.tier == t {
			sum = addTierSample(r, sum, &st)
		}
	}
	if st.subtotal.Sign() > 0 {
		lower := new(big.Rat).Add(st.exact, st.subtotal)
		st.lowerBound = lower.Quo(lower, big.NewRat(int64(st.runs), 1))
	}
	st.meanVal = -1.0
	if st.priced > 0 {
		st.meanVal, st.mean = spend.MeanUSD(sum, st.priced)
		st.exact.Quo(st.exact, big.NewRat(int64(st.priced), 1))
	}
	slices.Sort(st.harness)
	st.harness = slices.Compact(st.harness)
	return st
}

func estimateRecs(r *session, usage []readcommon.ContractUsage) []costRec {
	var recs []costRec
	var bad []string
	files, gerr := filepath.Glob(filepath.Join(r.repoRoot, ".verdict", "state", "*", readcommon.CostFile))
	if gerr != nil {
		files = nil
	}
	slices.Sort(files)
	for _, f := range files {
		fileRecs, idents, ok := readCostRecs(f)
		if !ok {
			// The warning is user-visible: glob returns OS separators,
			// so Windows would print `.verdict\state\2\cost.json` where every
			// bundle path uses slashes.
			bad = append(bad, filepath.ToSlash(f))
			continue
		}
		joinMeasured(fileRecs, usage, f)
		recs = append(recs, unownedRecs(fileRecs, idents, filepath.Dir(f))...)
	}
	measured, badLedgers := measuredRunRecs(r.repoRoot)
	if bad = append(bad, badLedgers...); len(bad) > 0 {
		r.Warn(fmt.Sprintf("cost history unreadable — skipped from estimate: %s ", strings.Join(bad, " ")))
	}
	return append(recs, measured...)
}

func measuredRunRecs(repoRoot string) (recs []costRec, bad []string) {
	for _, dir := range historyBundles(repoRoot) {
		if _, err := spend.ReadLedger(dir); err != nil {
			bad = append(bad, filepath.ToSlash(filepath.Join(dir, spend.LedgerFile)))
		}
		recs = append(recs, invocationRecs(dir)...)
	}
	return recs, bad
}

func historyBundles(repoRoot string) []string {
	dirs, err := filepath.Glob(filepath.Join(repoRoot, ".verdict", "state", "*"))
	if err != nil {
		return nil
	}
	slices.Sort(dirs)
	return slices.DeleteFunc(dirs, func(dir string) bool {
		return !readcommon.IsDir(dir) || spend.IsCheckout(dir)
	})
}

func invocationRecs(dir string) []costRec {
	var recs []costRec
	for _, run := range spend.InvocationRuns(dir) {
		if !run.Complete {
			recs = append(recs, costRec{tier: tierStandard, subtotal: run.USD})
			continue
		}
		recs = append(recs, costRec{tier: tierStandard, measured: run.USD})
	}
	return recs
}

type costIdent struct {
	at        any
	execution string
}

func unownedRecs(recs []costRec, idents []costIdent, dir string) []costRec {
	owned := spend.InvocationOwner(dir)
	kept := make([]costRec, 0, len(recs))
	for i := range recs {
		if !owned(idents[i].execution, idents[i].at) {
			kept = append(kept, recs[i])
		}
	}
	return kept
}

func measuredUsage(r *session) ([]readcommon.ContractUsage, error) {
	//nolint:wrapcheck // typed refusal passes through untouched so the edge renders its code/message
	return readcommon.ReadContractUsage(r.env)
}

func joinMeasured(fileRecs []costRec, usage []readcommon.ContractUsage, path string) {
	info, err := os.Stat(path)
	if err != nil || len(fileRecs) == 0 {
		return
	}
	match := readcommon.MatchContractUsage(usage, info.ModTime())
	if match == nil || match.USD == nil {
		return
	}
	usd, ok := spend.ParseAmount(strconv.FormatFloat(*match.USD, 'f', -1, floatBitSize))
	if !ok {
		return
	}
	last := len(fileRecs) - 1
	fileRecs[last].measured = usd
	fileRecs[last].usageSource = match.Source
}

func addTierSample(r costRec, sum float64, st *tierStat) float64 {
	st.runs++
	sum, st.priced = tierPriced(r, sum, st.exact, st.priced)
	if r.measured == nil {
		if !r.has && r.subtotal != nil {
			st.subtotal.Add(st.subtotal, r.subtotal)
		}
		return sum
	}
	st.measured++
	if r.usageSource != "" {
		st.harness = append(st.harness, r.usageSource)
	}
	return sum
}

func tierPriced(r costRec, sum float64, exact *big.Rat, priced int) (float64, int) {
	if r.measured != nil {
		exact.Add(exact, r.measured)
		f, _ := r.measured.Float64()
		return sum + f, priced + 1
	}
	if r.has {
		f, err := strconv.ParseFloat(r.usd, numBitSize)
		rat, ok := new(big.Rat).SetString(r.usd)
		if err == nil && ok {
			exact.Add(exact, rat)
			return sum + f, priced + 1
		}
	}
	return sum, priced
}

func jsonNumber(lit string) any {
	if lit == "" {
		return nil
	}
	return jq.Number(lit)
}

func jsonFloat(lit string) any {
	return jsonNumber(lit)
}

func writeBudgetReceipt(ctx context.Context, r *session, st *budgetState, dir, now string) *core.RefusalError {
	if !st.receiptNeeded {
		return nil
	}
	rc := jq.NewObj("at", now)
	receiptProjectionBody(st, rc)
	rc.Set("consent", "--consent-over-budget")
	path := dir + "/" + spend.LedgerFile
	unlock, err := storelock.AcquireContext(ctx, path, storelock.DefaultWait)
	if err != nil {
		if ref := canceledRead(ctx); ref != nil {
			return ref
		}
		return receiptFailed(path, err)
	}
	defer unlock()
	rows, err := spend.ReadLedger(dir)
	if err != nil {
		return readcommon.SpendUnreadable(err)
	}
	raw := []byte(budgetLedger(rows, rc) + newline)
	if err := spend.CheckLedger(raw, 0); err != nil {
		return receiptRejected(path, err)
	}
	if err := atomic.WriteFile(path, raw); err != nil {
		return receiptFailed(path, err)
	}
	fmt.Fprint(r.Human, core.Msgf("» receipt: %s recorded in %s (%s)\n",
		receiptKind(st), path, receiptSummary(st)))
	return nil
}

func receiptFailed(path string, err error) *core.RefusalError {
	fix := " — make the bundle directory writable, then re-run"
	switch {
	case errors.Is(err, storelock.ErrBusy):
		fix = " — another run is writing it; re-run once that run finishes"
	case errors.Is(err, storelock.ErrUnsafe), errors.Is(err, storepath.ErrLinked):
		fix = ""
	}
	return &core.RefusalError{Code: "record-failed", Message: core.Msgf(
		"could not record the consented run in %s: %v%s", path, err, fix)}
}

func receiptRejected(path string, err error) *core.RefusalError {
	return &core.RefusalError{Code: "record-failed", Message: core.Msgf(
		"could not record the consented run in %s: %v", path, err)}
}

const receiptRoom = 64 << 10

func checkConsentedLedger(consent bool, dir string) *core.RefusalError {
	if !consent {
		return nil
	}
	rows, err := spend.ReadLedger(dir)
	if err != nil {
		return readcommon.SpendUnreadable(err)
	}
	if err := spend.CheckLedger([]byte(budgetLedger(rows, jq.NewObj())), receiptRoom); err != nil {
		return receiptRejected(dir+"/"+spend.LedgerFile, err)
	}
	return nil
}

func budgetLedger(rows []any, rc *jq.Obj) string {
	if rows == nil {
		return "[" + rc.MarshalPretty() + "]"
	}
	return strings.TrimSuffix(jq.PrettyOrdered(append(rows, rc)), newline)
}
