package config

import (
	"encoding/json"
	"math/big"
	"strconv"

	spendpolicy "github.com/stainless-code/verdict/internal/spend"
)

// GroupBudget is one resolved plan group's spend contract: the guard and the
// effort tier the group's own captured files resolve to, and the files that
// selected them. Files are disjoint across budgets, so a path shared by two
// scopes is counted once.
type GroupBudget struct {
	GroupID        string
	Effort         string
	GuardUSD       string
	Source         string
	Files          []string
	EffortExplicit bool
}

// GroupCostAttribution is one historic cost record's claim about a group: the
// stable plan group id, the effort tier it ran at, and the exact decimal
// estimate it reported.
type GroupCostAttribution struct {
	Group  string
	Effort string
	EstUSD string
}

// CostSample is one historic cost record together with the capture it belongs
// to. The reader validates Binding against that record's own saved run.json
// before the sample reaches this model, so no current-run binding is assumed
// or normalized here.
type CostSample struct {
	Binding RunBinding
	Costs   []GroupCostAttribution
}

// GroupSpend is one group's evaluation: its guard, the projection the
// attributable history supports, and whether it is known and over its guard.
type GroupSpend struct {
	GroupID    string
	Effort     string
	GuardUSD   string
	Source     string
	Projection string
	Known      bool
	OverGuard  bool
}

// GroupSpendReport is the whole-run evaluation: every group's verdict, the
// exact aggregate of the known projections, and whether the aggregate exceeds
// the personal limit. Unknown is never zero: TotalKnown stays false and Total
// stays empty unless every group is priced.
type GroupSpendReport struct {
	Total                     string
	PersonalLimit             string
	KnownSubtotal             string
	Groups                    []GroupSpend
	KnownSubtotalOverPersonal bool
	TotalKnown                bool
	OverPersonal              bool
}

// RunBinding identifies the capture a cost record claims to price: only a
// record bound to this run and these captured inputs may price its groups.
type RunBinding struct {
	Run          string
	InputsSHA256 string
}

// GroupBudgets derives each resolved plan group's guard and effort from the
// file resolutions its captured file list selects. A path already claimed by
// an earlier group is skipped, so overlapping scopes cannot double count.
func GroupBudgets(res *Resolved) []GroupBudget {
	if res == nil {
		return nil
	}
	claimed := make(map[string]bool, len(res.Files))
	out := make([]GroupBudget, 0, len(res.Plan.Groups))
	for i := range res.Plan.Groups {
		out = append(out, res.groupBudget(&res.Plan.Groups[i], claimed))
	}
	return out
}

func (r *Resolved) groupBudget(group *PlanGroup, claimed map[string]bool) GroupBudget {
	budget := GroupBudget{GroupID: group.ID, Effort: r.Defaults.Values.Effort}
	for _, path := range group.Files {
		if claimed[path] {
			continue
		}
		file, ok := r.fileResolution(path)
		if !ok {
			continue
		}
		claimed[path] = true
		budget.Files = append(budget.Files, path)
		budget.inherit(&file)
	}
	if origin, ok := r.Defaults.Origins["budget_usd"]; ok && budget.GuardUSD == "" {
		budget.GuardUSD, budget.Source = r.Defaults.Values.BudgetDisplay, origin.Source
	}
	return budget
}

func (b *GroupBudget) inherit(file *FileResolution) {
	if file.Defaults.Values.BudgetUSD != nil && b.GuardUSD == "" {
		b.GuardUSD = decimalLiteral(*file.Defaults.Values.BudgetUSD)
		b.Source = file.Defaults.Origins["budget_usd"].Source
	}
	if layer := file.Defaults.Origins["effort"].Layer; layer != "" && layer != LayerBuiltIn {
		b.Effort, b.EffortExplicit = file.Defaults.Values.Effort, true
	}
}

func (r *Resolved) fileResolution(path string) (FileResolution, bool) {
	for i := range r.Files {
		if r.Files[i].Path == path {
			return r.Files[i], true
		}
	}
	return FileResolution{}, false
}

// EvaluateGroupSpend prices every resolved group from historic samples and
// compares the groups and their exact aggregate against the group guards and
// the personal whole-run limit. Each sample was validated against its own
// capture, so several past records for one group legitimately contribute (their
// mean is the estimate). A group duplicated inside one record is ambiguous and
// stays unknown, and an unknown group keeps the aggregate unknown rather than
// zero; known groups still report their own guard verdict.
func EvaluateGroupSpend(groups []GroupBudget, samples []CostSample, personalLimit string) GroupSpendReport {
	rep := GroupSpendReport{Groups: make([]GroupSpend, 0, len(groups))}
	rep.PersonalLimit = personalLimit
	total := new(big.Rat)
	allKnown := len(groups) > 0
	for i := range groups {
		group := &groups[i]
		spend := GroupSpend{
			GroupID: group.GroupID, Effort: group.Effort, GuardUSD: group.GuardUSD, Source: group.Source,
		}
		if tier, est, ok := estimateGroup(group, samples); ok {
			spend.Effort, spend.Projection, spend.Known = tier, formatDecimal(est), true
			spend.OverGuard = exceeds(est, rationalOf(group.GuardUSD))
			total.Add(total, est)
		} else {
			allKnown = false
		}
		rep.Groups = append(rep.Groups, spend)
	}
	if allKnown {
		rep.Total, rep.TotalKnown = formatDecimal(total), true
		rep.OverPersonal = exceeds(total, rationalOf(personalLimit))
		return rep
	}
	if priced := pricedCount(rep.Groups); priced > 0 {
		rep.KnownSubtotal = formatDecimal(total)
		rep.KnownSubtotalOverPersonal = exceeds(total, rationalOf(personalLimit))
	}
	return rep
}

func pricedCount(groups []GroupSpend) int {
	count := 0
	for i := range groups {
		if groups[i].Known {
			count++
		}
	}
	return count
}

func estimateGroup(group *GroupBudget, samples []CostSample) (string, *big.Rat, bool) {
	tier, ok := groupTier(group, samples)
	if !ok {
		return "", nil, false
	}
	sum, picked := new(big.Rat), 0
	for i := range samples {
		est, ok := sampleEstimate(&samples[i], group, tier)
		if !ok {
			return "", nil, false
		}
		if est == nil {
			continue
		}
		sum.Add(sum, est)
		picked++
	}
	if picked == 0 {
		return "", nil, false
	}
	return tier, new(big.Rat).Quo(sum, new(big.Rat).SetInt64(int64(picked))), true
}

func groupTier(group *GroupBudget, samples []CostSample) (string, bool) {
	if group.EffortExplicit {
		return group.Effort, true
	}
	return mostUsedTier(group.GroupID, samples)
}

func mostUsedTier(groupID string, samples []CostSample) (string, bool) {
	counts := tierCounts(groupID, samples)
	best, bestCount := "", 0
	for _, tier := range effortOrder() {
		if counts[tier] >= bestCount && counts[tier] > 0 {
			best, bestCount = tier, counts[tier]
		}
	}
	return best, best != ""
}

func tierCounts(groupID string, samples []CostSample) map[string]int {
	counts := map[string]int{}
	for i := range samples {
		for j := range samples[i].Costs {
			if cost := &samples[i].Costs[j]; cost.Group == groupID {
				counts[cost.Effort]++
			}
		}
	}
	return counts
}

const (
	effortCheap    = "cheap"
	effortStandard = "standard"
	effortDeep     = "deep"
)

func effortOrder() []string { return []string{effortCheap, effortStandard, effortDeep} }

func sampleEstimate(sample *CostSample, group *GroupBudget, tier string) (*big.Rat, bool) {
	if sample.Binding.Run == "" || sample.Binding.InputsSHA256 == "" {
		return nil, false
	}
	named, atTier, est := scanSample(sample, group.GroupID, tier)
	if named > 1 || atTier > 1 || (atTier == 1 && est == nil) {
		return nil, false
	}
	return est, true
}

func scanSample(sample *CostSample, groupID, tier string) (named, atTier int, est *big.Rat) {
	for j := range sample.Costs {
		cost := &sample.Costs[j]
		if cost.Group != groupID {
			continue
		}
		named++
		if cost.Effort == tier {
			atTier++
			est = rationalOf(cost.EstUSD)
		}
	}
	return named, atTier, est
}

func rationalOf(lit string) *big.Rat {
	rat, ok := parseDecimal(lit)
	if !ok {
		return nil
	}
	return rat
}

func exceeds(projected, guard *big.Rat) bool {
	if projected == nil || guard == nil {
		return false
	}
	return projected.Cmp(guard) > 0
}

func parseDecimal(lit string) (*big.Rat, bool) {
	if lit == "" {
		return nil, false
	}
	rat, ok := new(big.Rat).SetString(lit)
	if !ok || rat.Sign() < 0 {
		return nil, false
	}
	return rat, true
}

const decFloatBits = 64

const (
	decBaseTwo  = 2
	decBaseFive = 5
)

const decFracDigits = 6

func formatDecimal(rat *big.Rat) string {
	if rat == nil {
		return ""
	}
	if rat.IsInt() {
		return rat.Num().String()
	}
	if scale, ok := decimalScale(rat.Denom()); ok {
		return rat.FloatString(scale)
	}
	return rat.FloatString(decFracDigits)
}

func decimalScale(den *big.Int) (int, bool) {
	rest := new(big.Int).Set(den)
	twos, fives := 0, 0
	two, five := big.NewInt(decBaseTwo), big.NewInt(decBaseFive)
	zero := big.NewInt(0)
	for new(big.Int).Rem(rest, two).Cmp(zero) == 0 {
		rest.Div(rest, two)
		twos++
	}
	for new(big.Int).Rem(rest, five).Cmp(zero) == 0 {
		rest.Div(rest, five)
		fives++
	}
	if rest.Cmp(big.NewInt(1)) != 0 {
		return 0, false
	}
	return max(twos, fives), true
}

func decimalLiteral(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, decFloatBits)
}

// ReadGroupCosts reads the per-group cost claims bound to the current capture:
// each schema-v2 record whose run and inputs hash match the verified bundle
// contributes one sample, and only its own group_costs entries. Top-level
// fields this build does not know are ignored, because history outlives its
// writer: one run's stray field never makes another run's estimate unreadable.
// An unreadable group entry is still malformed evidence, never a priced group:
// the strict nested shape keeps unknown fields out of the estimate.
func ReadGroupCosts(rs *RunState, path string) ([]CostSample, string) {
	if rs == nil {
		return nil, LensUsageAbsent
	}
	raw, missing := readCostFile(path)
	if missing != "" {
		return nil, missing
	}
	doc, ref := decodeStrict(raw)
	if ref != nil {
		return nil, LensUsageMalformed
	}
	records, ok := lensRecords(doc)
	if !ok {
		return nil, LensUsageMalformed
	}
	samples, ok := boundSamples(records, rs)
	if !ok {
		return nil, LensUsageMalformed
	}
	if len(samples) == 0 {
		return nil, LensUsageUnbound
	}
	return samples, LensUsageRecorded
}

func boundSamples(records []map[string]any, rs *RunState) ([]CostSample, bool) {
	if !bindable(rs) {
		return nil, true
	}
	binding := RunBinding{Run: rs.Name, InputsSHA256: rs.InputsSHA256}
	samples := make([]CostSample, 0, len(records))
	for _, obj := range records {
		if !boundTo(obj, rs) {
			continue
		}
		costs, ok := boundGroupCosts(obj)
		if !ok {
			return nil, false
		}
		samples = append(samples, CostSample{Binding: binding, Costs: costs})
	}
	return samples, true
}

func groupCostsOf(record map[string]any) ([]GroupCostAttribution, bool) {
	raw, present := record["group_costs"]
	if !present || raw == nil {
		return nil, true
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]GroupCostAttribution, 0, len(list))
	for _, item := range list {
		cost, ok := groupCostEntry(item)
		if !ok {
			return nil, false
		}
		out = append(out, cost)
	}
	return out, true
}

func groupCostEntry(item any) (GroupCostAttribution, bool) {
	entry, ok := item.(map[string]any)
	if !ok || !knownKeys(entry, groupCostKeys) {
		return GroupCostAttribution{}, false
	}
	group, okG := entry["group"].(string)
	effort, okE := entry["effort"].(string)
	if !okG || !okE || group == "" || effort == "" {
		return GroupCostAttribution{}, false
	}
	cost := GroupCostAttribution{Group: group, Effort: effort}
	est, present := entry["est_usd"]
	if !present || est == nil {
		return cost, true
	}
	num, ok := est.(json.Number)
	if !ok {
		return GroupCostAttribution{}, false
	}
	cost.EstUSD = num.String()
	return cost, true
}

func boundGroupCosts(record map[string]any) ([]GroupCostAttribution, bool) {
	if _, present, valid := spendpolicy.RecordProjection(record); present && !valid {
		return nil, false
	}
	return groupCostsOf(record)
}
