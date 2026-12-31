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

// measuredPart is what spend receipts measured: rows receipts, partial of them
// of runs in which an agent did not say what it cost.
type measuredPart struct {
	usd     *big.Rat
	rows    int
	partial int
}

func (m *measuredPart) add(other measuredPart) {
	if other.usd == nil || other.rows == 0 {
		return
	}
	if m.usd == nil {
		m.usd = new(big.Rat)
	}
	m.usd.Add(m.usd, other.usd)
	m.rows += other.rows
	m.partial += other.partial
}

type costBucket struct {
	measured      measuredPart
	runs          int
	modelRuns     int
	input         float64
	output        float64
	est           float64
	inputUnknown  bool
	outputUnknown bool
	estKnown      bool
	estUnknown    bool
}

// Cost composes cost records from every served bundle by repository, ISO week,
// or model.
func (l *Layer) Cost(ctx context.Context, by string) (*View, error) {
	if !slices.Contains(costDimensions, by) {
		return nil, &core.RefusalError{Code: "bad-by", Message: core.Msgf(
			"%s cost by %q is unsupported (want repo, week, or model)", l.verb, by)}
	}
	aggregate := &costAggregate{view: l.newView(), by: by, buckets: map[string]*costBucket{}}
	collectBundles(ctx, l, aggregate)
	return aggregate.result(), nil
}

type costAggregate struct {
	buckets  map[string]*costBucket
	view     *View
	by       string
	measured measuredPart
	aggregateState
}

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
	rollup := readcommon.CostRollup(dir)
	if len(rollup.Warns) > 0 {
		a.fail(root, bundle, "corrupt-store", strings.Join(rollup.Warns, "; "))
		return
	}
	measured := rollupMeasured(rollup.Cost)
	if !present && measured.rows == 0 {
		a.fail(root, bundle, "missing-cost", "cost record is absent")
		return
	}
	a.measured.add(measured)
	if a.by == keyModel {
		addModelRecords(a.buckets, records)
		return
	}
	label := costLabel(a.by, bundleRepo(dir), dir)
	addRollupBucket(a.buckets, label, rollup.Cost, records)
	costBucketFor(a.buckets, label).measured.add(measured)
}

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

func rollupMeasured(cost *jq.Obj) measuredPart {
	lit, ok := field(cost, readcommon.KeyMeasuredUSD).(jq.Number)
	if !ok {
		return measuredPart{}
	}
	usd, ok := spend.ParseAmount(string(lit))
	if !ok {
		return measuredPart{}
	}
	rows, _ := jq.IntOf(field(cost, readcommon.KeyMeasuredReceipts))
	partial, _ := jq.IntOf(field(cost, readcommon.KeyMeasuredPartial))
	return measuredPart{usd: usd, rows: rows, partial: partial}
}

func (a *costAggregate) result() *View {
	rows := costRows(a.buckets, a.by)
	var totals any = costTotals(a.buckets, a.by, a.measured)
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
		addMeasuredKeys(row, buckets[key].measured)
		rows = append(rows, row)
	}
	return rows
}

func addMeasuredKeys(obj *jq.Obj, measured measuredPart) {
	if measured.rows == 0 || measured.usd == nil {
		return
	}
	obj.Set(readcommon.KeyMeasuredUSD, jq.Number(spend.FormatRat(measured.usd)))
	obj.Set(readcommon.KeyMeasuredReceipts, measured.rows)
	if measured.partial > 0 {
		obj.Set(readcommon.KeyMeasuredPartial, measured.partial)
	}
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

func costTotals(buckets map[string]*costBucket, by string, measured measuredPart) *jq.Obj {
	total := sumCostBuckets(buckets)
	totals := jq.NewObj(
		"runs", total.runs,
		"model_runs", total.modelRuns,
		keyInputTokens, measuredCost(total.input, total.inputUnknown),
		keyOutputTokens, measuredCost(total.output, total.outputUnknown),
		"total_tokens", measuredCost(total.input+total.output, total.inputUnknown || total.outputUnknown),
		"est_usd", costEstimate(by, total),
	)
	addMeasuredKeys(totals, measured)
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
