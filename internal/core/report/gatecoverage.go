package reportcore

import (
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/coverage"
	"github.com/stainless-code/verdict/internal/core/risk"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	chunksManifest  = "/chunks/manifest.json"
	coverageWarn    = "warn"
	coverageRequire = "require"
	fieldCoverage   = "coverage"
	fieldChunkCov   = "chunk_coverage"
	fieldPercent    = "percent"
	fieldAttested   = "attested"
	fieldTotal      = "total"
	fieldExempt     = "exempt"
	fieldGaps       = "gaps"
	coverageAdvise  = " — coverage is advisory (--coverage warn)"
	fullPercent     = 100
)

type storedCoverage struct {
	sum    *core.CoverageSummary
	chunks *core.ChunkCoverage
	head   string
	found  bool
}

// readStoredCoverage reads the attestation of the one review the gate judges.
func readStoredCoverage(reviews *readcommon.StoredReceipts) storedCoverage {
	judged := reviews.Judged()
	if judged == nil {
		return storedCoverage{}
	}
	out := storedCoverage{head: judged.Identity, found: judged == reviews.Current}
	if !out.found {
		return out
	}
	if summary, ok := jq.AsMap(judged.Doc[fieldCoverage]); ok {
		out.sum = summaryOf(summary)
	}
	if chunks, ok := jq.AsMap(judged.Doc[fieldChunkCov]); ok {
		out.chunks = chunkCoverageOf(chunks)
	}
	return out
}

func chunkCoverageOf(m map[string]any) *core.ChunkCoverage {
	return &core.ChunkCoverage{Attested: intAt(m, fieldAttested), Total: intAt(m, fieldTotal)}
}

func summaryOf(m map[string]any) *core.CoverageSummary {
	return &core.CoverageSummary{
		Percent:  percentAt(m),
		Attested: intAt(m, fieldAttested),
		Total:    intAt(m, fieldTotal),
		Exempt:   intAt(m, fieldExempt),
		Gaps:     intAt(m, fieldGaps),
	}
}

func percentAt(m map[string]any) *int {
	f, ok := readcommon.NumVal(m[fieldPercent])
	if !ok {
		return nil
	}
	n := int(f)
	return &n
}

func intAt(m map[string]any, key string) int {
	f, ok := readcommon.NumVal(m[key])
	if !ok {
		return 0
	}
	return int(f)
}

func coverageIdentity(st *state) string {
	return risk.CoverageIdentity(st.dir, st.headSHA)
}

func gateCoverageCheck(st *state) core.GateDimension {
	status, detail, count := coverageVerdict(st, readStoredCoverage(&st.reviews))
	if note := readcommon.UntrackedNote(st.dir); note != "" {
		detail += "; " + note
	}
	if status == dimFail || status == dimUnknown {
		return coveragePosture(st, status, detail, count)
	}
	return core.GateDimension{ID: dimCoverage, Status: status, Count: count, Detail: detail}
}

func coveragePosture(st *state, status, detail string, count *int) core.GateDimension {
	if st.flags.Coverage == coverageWarn {
		st.warn("coverage: " + detail + coverageAdvise)
		return core.GateDimension{
			ID: dimCoverage, Status: dimSkip, Count: count,
			Detail: detail + coverageAdvise,
		}
	}
	return core.GateDimension{ID: dimCoverage, Status: status, Count: count, Detail: detail}
}

func coverageVerdict(st *state, cov storedCoverage) (string, string, *int) {
	if isRegular(st.dir + chunksManifest) {
		return chunkVerdict(st, cov)
	}
	return rangeVerdict(st, cov)
}

func coverageLabel(key string) string {
	if digest, ok := strings.CutPrefix(key, "diff:"); ok {
		return "diff " + readcommon.ShortSHA(digest)
	}
	return "HEAD " + readcommon.ShortSHA(key)
}

func receiptShortfall(st *state, cov storedCoverage) string {
	key := coverageIdentity(st)
	switch {
	case st.reviews.Broken != "":
		return st.reviews.Broken + " cannot be read, so nobody knows what the newest review covered"
	case key == "":
		return "stored coverage absent — the bundle records no HEAD to key it to"
	case !cov.found && cov.head != "":
		return "stored coverage is for " + coverageLabel(cov.head) + ", not " + coverageLabel(key)
	case !cov.found:
		return "stored coverage absent for " + coverageLabel(key) + " — no completed post or record"
	}
	return ""
}

func rangeVerdict(st *state, cov storedCoverage) (string, string, *int) {
	if gap := receiptShortfall(st, cov); gap != "" {
		return dimUnknown, gap, nil
	}
	if cov.sum == nil {
		return dimUnknown, "stored coverage absent for " + coverageLabel(coverageIdentity(st)) +
			" — the receipt carries no coverage[] attestation", nil
	}
	return receiptVerdict(cov.sum)
}

func chunkVerdict(st *state, cov storedCoverage) (string, string, *int) {
	if gap := receiptShortfall(st, cov); gap != "" {
		return dimUnknown, gap, nil
	}
	if cov.chunks == nil {
		return dimUnknown, "stored coverage absent for " + coverageLabel(coverageIdentity(st)) +
			" — the receipt predates the chunk attestation", nil
	}
	return chunkReceiptVerdict(cov.chunks)
}

func chunkReceiptVerdict(c *core.ChunkCoverage) (string, string, *int) {
	if c.Total == 0 {
		return dimUnknown, "stored chunk attestation names no chunk to grade", nil
	}
	if missing := c.Total - c.Attested; missing > 0 {
		return dimFail, strconv.Itoa(missing) + " of " + strconv.Itoa(c.Total) +
			" chunk(s) unattested", new(missing)
	}
	return dimPass, strconv.Itoa(c.Attested) + "/" + strconv.Itoa(c.Total) + " chunk(s) attested", new(0)
}

func receiptVerdict(sum *core.CoverageSummary) (string, string, *int) {
	if sum.Total == 0 {
		return dimPass, unmeasuredDetail(sum.Exempt), new(0)
	}
	percent := 0
	if sum.Percent != nil {
		percent = *sum.Percent
	}
	if sum.Gaps > 0 || percent < fullPercent {
		return dimFail, strconv.Itoa(sum.Gaps) + " unattested range(s) at " +
			strconv.Itoa(percent) + "% of " + coverage.Basis + linesDetail(sum), new(sum.Gaps)
	}
	return dimPass, strconv.Itoa(fullPercent) + "% of " + coverage.Basis + " attested" + linesDetail(sum), new(0)
}

func unmeasuredDetail(exempt int) string {
	if exempt > 0 {
		return "nothing changed to measure (" + strconv.Itoa(exempt) + " file(s) exempt)"
	}
	return "nothing changed to measure"
}

func linesDetail(sum *core.CoverageSummary) string {
	return " (" + strconv.Itoa(sum.Attested) + "/" + strconv.Itoa(sum.Total) + " lines)"
}
