package query

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
)

const (
	costNext         = "write measured spend to the bundle's cost.json, then re-run"
	costUnattributed = "unattributed"
	costRoundScale   = 10000
)

type costBucket struct {
	// measured is the rollup's settled spend, exact: the rollup carries the
	// receipts' own decimal, and a float would round or drift it.
	measured      *big.Rat
	runs          int
	modelRuns     int
	input         float64
	output        float64
	est           float64
	measuredRows  int
	inputUnknown  bool
	outputUnknown bool
	estKnown      bool
	estUnknown    bool
}

// Cost composes cost records from every served bundle by repository, ISO week,
// or model. A bad store invalidates aggregate numbers instead of making a
// smaller sum look complete.
func (l *Layer) Cost(ctx context.Context, by string) (*View, error) {
	if !slices.Contains(costDimensions, by) {
		return nil, &core.RefusalError{Code: "bad-by", Message: core.Msgf(
			"%s cost by %q is unsupported (want repo, week, or model)", l.verb, by)}
	}
	aggregate := &costAggregate{view: l.newView(), by: by, buckets: map[string]*costBucket{}}
	collectBundles(ctx, l, aggregate)
	return aggregate.result(), nil
}

type costAggregate struct { //nolint:govet // the dimension and its measured sum read before the embedded state
	buckets map[string]*costBucket
	view    *View
	by      string
	// measured is the spend these bundles' receipts settled, summed the way
	// report --cost sums it, and the receipts that priced it.
	measured     *big.Rat
	measuredRows int
	aggregateState
}

// costBucket is one dimension's summed records.

func (a *costAggregate) addBundle(layer *Layer, root Root, bundle string, known map[string]bool) {
	dir, ok := a.observeBundle(layer, root, bundle, known)
	if !ok {
		return
	}
	records, bad, present := costRecords(dir)
	if bad {
		a.fail(root, bundle, "corrupt-store", "cost record is unreadable")
		return
	}
	// The receipts join is the one rollup report --cost, the provenance
	// footer, and the fetch estimate read, so the query layer reads it too: a
	// bundle whose spend lives only in settled receipts is priced, not
	// missing.
	rollup := readcommon.CostRollup(dir)
	if len(rollup.Warns) > 0 {
		a.fail(root, bundle, "corrupt-store", strings.Join(rollup.Warns, "; "))
		return
	}
	measured, measuredRows := rollupMeasured(rollup.Cost)
	if !present && measuredRows == 0 {
		a.fail(root, bundle, "missing-cost", "cost record is absent")
		return
	}
	a.addMeasuredTotal(measured)
	a.measuredRows += measuredRows
	if a.by == keyModel {
		addModelRecords(a.buckets, records)
		return
	}
	label := costLabel(a.by, bundleRepo(dir), dir)
	addRollupBucket(a.buckets, label, rollup.Cost, records)
	addMeasured(costBucketFor(a.buckets, label), measured, measuredRows)
}

// observeBundle resolves one bundle and folds in what the scan saw of it. ok
// is false when the bundle cannot be read as a store at all.
func (a *costAggregate) observeBundle(layer *Layer, root Root, bundle string, known map[string]bool) (string, bool) {
	dir, ok, ref := layer.resolveAmong(root, bundle, known)
	if ref != nil || !ok {
		a.fail(root, bundle, "corrupt-store", "bundle could not be resolved")
		return "", false
	}
	inv := layer.inventory(root, bundle, dir)
	a.view.Sources = mergeSources(a.view.Sources, inv.sources)
	a.view.Warnings = append(a.view.Warnings, inv.notes...)
	a.partial = a.partial || inv.cut
	a.inventoryCut(inv.cut)
	return dir, true
}

// rollupMeasured reads the measured spend one bundle's rollup joined from its
// receipts, and how many receipts contributed.
func rollupMeasured(cost *jq.Obj) (*big.Rat, int) {
	lit, ok := field(cost, readcommon.KeyMeasuredUSD).(jq.Number)
	if !ok {
		return nil, 0
	}
	usd, ok := spend.ParseAmount(string(lit))
	if !ok {
		return nil, 0
	}
	rows, _ := jq.IntOf(field(cost, readcommon.KeyMeasuredReceipts))
	return usd, rows
}

// addMeasuredTotal folds one bundle's measured spend into the run's own sum.
func (a *costAggregate) addMeasuredTotal(usd *big.Rat) {
	if usd == nil {
		return
	}
	if a.measured == nil {
		a.measured = new(big.Rat)
	}
	a.measured.Add(a.measured, usd)
}

// addMeasured folds one bundle's measured spend into its bucket.
func addMeasured(bucket *costBucket, usd *big.Rat, rows int) {
	if rows == 0 || usd == nil {
		return
	}
	if bucket.measured == nil {
		bucket.measured = new(big.Rat)
	}
	bucket.measured.Add(bucket.measured, usd)
	bucket.measuredRows += rows
}

func (a *costAggregate) result() *View {
	rows := costRows(a.buckets, a.by)
	var totals any = costTotals(a.buckets, a.by, a.measured, a.measuredRows)
	if a.partial {
		totals = nil
		rows = []any{}
	}
	partial := a.partial || a.unknownMeasurements()
	a.view.Data = jq.NewObj(
		"cost", jq.NewObj("by", a.by, "rows", rows, "totals", totals),
		keyPartial, partial,
		keySources, sourcesWire(a.view.Sources),
		keyErrors, errorsWire(a.errs),
	)
	a.receipt(a.view.Data, len(rows))
	a.view.Errors = a.errs
	a.view.Next = costNext
	return a.view
}

func addModelRecords(buckets map[string]*costBucket, records []any) {
	for _, record := range records {
		models, _ := readcommon.CostModels(record)
		if len(models) == 0 {
			costBucketFor(buckets, costUnattributed).runs++
			addCostRecord(buckets, costUnattributed, nil)
			continue
		}
		addNamedModels(buckets, models)
	}
}

func addNamedModels(buckets map[string]*costBucket, models []any) {
	seen := map[string]bool{}
	for _, model := range models {
		name, ok := field(model, "name").(string)
		if !ok || name == "" {
			name = costUnattributed
		}
		if !seen[name] {
			costBucketFor(buckets, name).runs++
			seen[name] = true
		}
		addCostRecord(buckets, name, []any{model})
	}
}

func costRecords(dir string) ([]any, bool, bool) {
	var records []any
	presentAny := false
	files := readcommon.CostFiles(dir)
	for _, file := range files {
		recs, present, valid := readcommon.CostFileRecords(file)
		if !valid {
			return nil, true, true
		}
		if present {
			presentAny = true
			records = append(records, recs...)
		}
	}
	return records, false, presentAny
}

func addRollupBucket(buckets map[string]*costBucket, label string, rollup *jq.Obj, records []any) {
	bucket := costBucketFor(buckets, label)
	runs, _ := jq.IntOf(field(rollup, "runs"))
	bucket.runs += runs
	for _, record := range records {
		models, _ := readcommon.CostModels(record)
		bucket.modelRuns += len(models)
		addCostMeasurements(bucket, models)
		est, ok := readcommon.CostEstimate(record)
		if ok {
			bucket.est += est
			bucket.estKnown = true
		} else {
			bucket.estUnknown = true
		}
	}
}

func costLabel(by, repo, dir string) string {
	switch by {
	case "repo":
		if repo == "" {
			return costUnattributed
		}
		return repo
	case "week":
		posted, ok := readcommon.OpenBundle(dir).PostedAt()
		stamp, err := time.Parse(time.RFC3339, posted)
		if !ok || err != nil {
			return "undated"
		}
		year, week := stamp.UTC().ISOWeek()
		return fmt.Sprintf("%04d-W%02d", year, week)
	default:
		return ""
	}
}

func addCostRecord(buckets map[string]*costBucket, name string, models []any) {
	bucket := costBucketFor(buckets, name)
	bucket.modelRuns += len(models)
	addCostMeasurements(bucket, models)
}

func addCostMeasurements(bucket *costBucket, models []any) {
	for _, model := range models {
		input, inputKnown := readcommon.NumVal(field(model, "input_tokens"))
		output, outputKnown := readcommon.NumVal(field(model, "output_tokens"))
		if inputKnown {
			bucket.input += input
		} else {
			bucket.inputUnknown = true
		}
		if outputKnown {
			bucket.output += output
		} else {
			bucket.outputUnknown = true
		}
	}
}

func costBucketFor(buckets map[string]*costBucket, key string) *costBucket {
	if buckets[key] == nil {
		buckets[key] = &costBucket{}
	}
	return buckets[key]
}

func costRows(buckets map[string]*costBucket, by string) []any {
	keys := make([]string, 0, len(buckets))
	for key := range buckets {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	rows := make([]any, 0, len(keys))
	for _, key := range keys {
		row := jq.NewObj(
			"dimension", key,
			"runs", buckets[key].runs,
			"model_runs", buckets[key].modelRuns,
			keyInputTokens, measuredCost(buckets[key].input, buckets[key].inputUnknown),
			keyOutputTokens, measuredCost(buckets[key].output, buckets[key].outputUnknown),
			"total_tokens",
			measuredCost(buckets[key].input+buckets[key].output, buckets[key].inputUnknown || buckets[key].outputUnknown),
			"est_usd", costEstimate(by, buckets[key]),
		)
		addMeasuredKeys(row, buckets[key].measured, buckets[key].measuredRows)
		rows = append(rows, row)
	}
	return rows
}

// addMeasuredKeys carries a settled spend amount on one wire object: absent
// when no receipt priced it, so a bundle without receipts reads unchanged.
// The amount is the rollup's own, unrounded: report --cost reports it at the
// receipts' precision, and display rounding belongs to the human renderer.
func addMeasuredKeys(obj *jq.Obj, usd *big.Rat, rows int) {
	if rows == 0 || usd == nil {
		return
	}
	obj.Set(readcommon.KeyMeasuredUSD, jq.Number(spend.FormatRat(usd)))
	obj.Set(readcommon.KeyMeasuredReceipts, rows)
}

func costEstimate(by string, bucket *costBucket) any {
	if by == keyModel || !bucket.estKnown || bucket.estUnknown {
		return nil
	}
	return roundCost(bucket.est)
}

func measuredCost(value float64, unknown bool) any {
	if unknown {
		return nil
	}
	return roundCost(value)
}

func costTotals(buckets map[string]*costBucket, by string, measured *big.Rat, measuredRows int) *jq.Obj {
	total := sumCostBuckets(buckets)
	totals := jq.NewObj(
		"runs", total.runs,
		"model_runs", total.modelRuns,
		keyInputTokens, measuredCost(total.input, total.inputUnknown),
		keyOutputTokens, measuredCost(total.output, total.outputUnknown),
		"total_tokens", measuredCost(total.input+total.output, total.inputUnknown || total.outputUnknown),
		"est_usd", costEstimate(by, total),
	)
	addMeasuredKeys(totals, measured, measuredRows)
	return totals
}

func sumCostBuckets(buckets map[string]*costBucket) *costBucket {
	total := &costBucket{}
	for _, bucket := range buckets {
		total.runs += bucket.runs
		total.modelRuns += bucket.modelRuns
		total.input += bucket.input
		total.output += bucket.output
		total.est += bucket.est
		total.inputUnknown = total.inputUnknown || bucket.inputUnknown
		total.outputUnknown = total.outputUnknown || bucket.outputUnknown
		total.estKnown = total.estKnown || bucket.estKnown
		total.estUnknown = total.estUnknown || bucket.estUnknown
	}
	return total
}

func (a *costAggregate) unknownMeasurements() bool {
	for _, bucket := range a.buckets {
		if bucket.inputUnknown || bucket.outputUnknown || (a.by != keyModel && bucket.estUnknown) {
			return true
		}
	}
	return false
}

func roundCost(n float64) float64 {
	return math.Round(n*costRoundScale) / costRoundScale
}
