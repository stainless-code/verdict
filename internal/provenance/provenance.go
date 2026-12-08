// Package provenance owns the bundle-provenance triple (tool version,
// prompt-set hash, cost-record model) plus the P1 footer receipt, the P1
// confidence basis line, and the P2 permalink evidence-link garnish. In the
// record verb these only surface as warnings: the body they annotate is a
// post-time artifact, so record computes the garnish, warns, and discards.
package provenance

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	skillfs "github.com/stainless-code/verdict"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
	"github.com/stainless-code/verdict/internal/untrusted"
)

var promptFiles = []string{
	"PROCEDURE.md", "prompts/diagrams.md", "prompts/review.md",
	"prompts/system.md", "prompts/validate.md", "prompts/verifier.md",
}

// hashedFiles is the baseline prompt set plus every file that feeds the lean
// handoff (core, conditional sections, and ref sources). Duplicates collapse,
// so a ref that is also a baseline prompt moves the digest once.
func hashedFiles() []string {
	set := make(map[string]bool, len(promptFiles)+len(skillfs.HandoffFiles()))
	for _, f := range promptFiles {
		set[f] = true
	}
	for _, f := range skillfs.HandoffFiles() {
		set[f] = true
	}
	return slices.Sorted(maps.Keys(set))
}

// buildVersion is the release version injected at link time (GoReleaser
// -X main.version); empty for source builds, which read package.json.
var buildVersion string

// SetBuildVersion pins the release version for ToolVersion (and the footer
// derived from it). Call once at startup; empty keeps the source-build
// fallback. This is the test seam for the linked-version preference.
func SetBuildVersion(v string) {
	buildVersion = v
}

// ToolVersion reads the tool version beside the binary root, defaulting to
// [core.VersionUnknown] when the checkout marker is absent (the same degrade
// every version surface reports). A linked release version (installed
// binaries ship no package.json) wins over the file read.
func ToolVersion(root string) string {
	if buildVersion != "" {
		return buildVersion
	}
	raw, err := noblock.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return core.VersionUnknown
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return core.VersionUnknown
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return core.VersionUnknown
	}
	v := jq.StrOf(m["version"])
	if v == "" {
		return core.VersionUnknown
	}
	return v
}

// PromptsHash hashes the prompt set behind a review: each embedded file feeds
// "== <path> ==\n" plus its bytes plus "\n" into sha256, in sorted path
// order. Missing files contribute nothing; the empty set hashes as the
// sha256 of nothing. The binary serves every file, so the working directory
// cannot change the digest.
func PromptsHash() string {
	h := sha256.New()
	for _, f := range hashedFiles() {
		raw, err := skillfs.Read(f)
		if err != nil {
			continue
		}
		fmt.Fprintf(h, "== %s ==\n", f)
		h.Write(raw)
		h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// CostModel returns the first model of the latest cost record, or "" when
// absent or unreadable (callers store null, never invent).
func CostModel(dir string) string {
	records := readcommon.CostRecords(dir)
	if len(records) == 0 {
		return ""
	}
	return firstNameModel(records, len(records)-1)
}

// BundleProvenance emits the compact provenance triple for a bundle dir.
// tool_version comes from the posting binary (a linked release version, else
// root/package.json); prompts_hash prefers the bundle's recorded
// provenance.json value — the Procedure the agent got — and falls back to the
// running binary's embedded digest only when the file or field is absent;
// model comes from the bundle's latest cost record.
func BundleProvenance(root, dir string) string {
	ver, hash, model := Triple(root, dir)
	if recorded := readcommon.JSONRaw(dir+"/"+ReceiptFile, "prompts_hash"); recorded != "" {
		hash = recorded
	}
	var m any
	if model != "" {
		m = model
	}
	return jq.NewObj(
		"tool_version", ver,
		"prompts_hash", hash,
		"model", m,
	).MarshalCompact()
}

// Triple returns the provenance triple as separate values for embedding in
// larger stores.
func Triple(root, dir string) (toolVersion, promptsHash, model string) {
	return ToolVersion(root), PromptsHash(), CostModel(dir)
}

// Spend rolls the latest cost record into the footer tier and spend words,
// degrading silently (garnish, never a refusal).
func Spend(dir string) (tier, cost string) {
	rollup := readcommon.CostTotal(dir)
	if rollup.Phased {
		return phaseSpend(dir, rollup.Cost)
	}
	tier, cost = tierStandard, measuredOr(dir, unrecorded)
	records := readcommon.CostRecords(dir)
	if len(records) == 0 {
		return tier, cost
	}
	tier = readcommon.CostTier(records[len(records)-1])
	sum, n := sumEstimates(records)
	if n == 0 {
		return tier, cost
	}
	return tier, dollar + jqTostring(readcommon.Round4(sum))
}

// dollar prefixes every footer amount.
const dollar = "$"

// measuredOr prices a bundle no self-report priced from the receipts the
// agent CLIs priced (the self-review loop's spawns), else falls back.
func measuredOr(dir, fallback string) string {
	if measured := spend.MeasuredSpend(dir); measured.Rows > 0 {
		return dollar + spend.DisplayUSD(measured.USD)
	}
	return fallback
}

func sumEstimates(records []any) (float64, int) {
	sum, n := 0.0, 0
	for _, r := range records {
		if _, ok := r.(map[string]any); !ok {
			return sum, 0
		}
		est, ok := readcommon.CostEstimate(r)
		if !ok {
			continue
		}
		sum += est
		n++
	}
	return sum, n
}

// jqTostring renders a float the way jq's tostring does for ordinary
// magnitudes: integral values print without exponent below 1e21, and the
// shortest round-trip form otherwise.
func jqTostring(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < maxExactInt {
		return strconv.FormatInt(int64(f), decimalBase)
	}
	return strconv.FormatFloat(f, 'g', -1, floatBits)
}

// FileCount renders "N file(s)" or "files unrecorded".
func FileCount(dir string) string {
	if n, ok := prFileCount(dir); ok {
		return fileWords(n)
	}
	if n, ok := diffFileCount(dir); ok {
		return fileWords(n)
	}
	return "files unrecorded"
}

func prFileCount(dir string) (int, bool) {
	raw, err := noblock.ReadFile(filepath.Join(dir, prFile))
	if err != nil {
		return 0, false
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return 0, false
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return 0, false
	}
	files, ok := m["files"].([]any)
	if !ok {
		return 0, false
	}
	return len(files), true
}

func diffFileCount(dir string) (int, bool) {
	raw, err := noblock.ReadFile(filepath.Join(dir, "full.diff"))
	if err != nil {
		return 0, false
	}
	n := 0
	for ln := range strings.SplitSeq(string(raw), "\n") {
		if strings.HasPrefix(ln, "diff --git ") {
			n++
		}
	}
	if n == 0 {
		return 0, false
	}
	return n, true
}

func fileWords(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// HeadShort renders head_short: 7-char head, dirty, or unknown.
func HeadShort(dir string) string {
	if _, err := os.Stat(filepath.Join(dir, prFile)); err == nil {
		if hs := prHead(dir); hs != "" {
			return readcommon.ShortSHA(hs)
		}
		return unknown
	}
	return sourceHeadShort(dir)
}

func sourceHeadShort(dir string) string {
	raw, err := noblock.ReadFile(filepath.Join(dir, "source.json"))
	if err != nil {
		return unknown
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return unknown
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return unknown
	}
	if hs := jq.StrOf(m["head_sha"]); hs != "" {
		return readcommon.ShortSHA(hs)
	}
	// The dirty flag is read as `.dirty // false` and compared to "true", so a
	// JSON string "true" counts as dirty just like boolean true (R() mirrors
	// the -r rendering, including its pretty containers).
	if d, ok := m["dirty"]; ok && jq.R(jq.Alt(d, false)) == "true" {
		return "dirty"
	}
	return unknown
}

// prHead reads the head SHA via the provider-aware field rules.
func prHead(dir string) string {
	raw, err := noblock.ReadFile(filepath.Join(dir, prFile))
	if err != nil {
		return ""
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return ""
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return ""
	}
	prov := jq.StrOf(m["provider"])
	if prov == "" {
		hs := jq.StrOf(m["headRefOid"])
		return hs
	}
	hs := jq.StrOf(m["head_sha"])
	return hs
}

// OverrideModel renders the cost model: first cost model name, REVIEW_MODEL,
// or unrecorded.
func OverrideModel(dir, reviewModel string) string {
	records := readcommon.CostRecords(dir)
	if name := firstNameModel(records, 0); name != "" {
		return name
	}
	if reviewModel != "" {
		return reviewModel
	}
	return unrecorded
}

// firstNameModel reads one cost record's first model name, "" when absent or
// invalid. i indexes the record to read (0 for the first, -1 for the latest).
func firstNameModel(records []any, i int) string {
	if len(records) == 0 {
		return ""
	}
	if i < 0 {
		i += len(records)
	}
	models, ok := readcommon.CostModels(records[i])
	if !ok || len(models) == 0 {
		return ""
	}
	mm, ok := models[0].(map[string]any)
	if !ok {
		return ""
	}
	name, ok := mm["name"]
	if !ok || name == nil || name == false {
		return ""
	}
	return jq.Str(name)
}

// ReviewLink renders a factual review ref, or "".
func ReviewLink(dir string) string {
	m := postRecord(dir)
	if m == nil {
		return ""
	}
	rev, ok := m["review"].(map[string]any)
	if !ok {
		rev = nil
	}
	id, url := reviewRef(rev)
	if id == "" && url == "" {
		return ""
	}
	if id == "" {
		id = "posted"
	}
	if postedHeadMatches(dir, m) {
		return ""
	}
	if link := untrusted.LinkURL(url); link != "" {
		return "[review " + untrusted.CodeSpan(id) + "](" + link + ")"
	}
	return "review " + untrusted.CodeSpan(id)
}

func postRecord(dir string) map[string]any {
	return readcommon.PostRecord(dir)
}

func reviewRef(rev map[string]any) (string, string) {
	if rev == nil {
		return "", ""
	}
	var id string
	if rid, ok := rev["id"]; ok && rid != nil && rid != false {
		id = jq.Str(rid)
	}
	var url string
	if u, ok := rev["html_url"]; ok {
		url = jq.StrOf(u)
	}
	return id, url
}

func postedHeadMatches(dir string, m map[string]any) bool {
	posted := jq.StrOf(m["head"])
	if posted == "" {
		return false
	}
	current := bundleHead(dir)
	return current != "" && posted == current
}

func bundleHead(dir string) string {
	if _, err := os.Stat(filepath.Join(dir, prFile)); err == nil {
		return prHead(dir)
	}
	raw, err := noblock.ReadFile(filepath.Join(dir, "source.json"))
	if err != nil {
		return ""
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return ""
	}
	sm, ok := jq.AsMap(doc)
	if !ok {
		return ""
	}
	return jq.StrOf(sm["head_sha"])
}

func phaseSpend(dir string, cost *jq.Obj) (string, string) {
	records := readcommon.CostRecords(dir)
	var tier string
	if len(records) > 0 {
		tier = readcommon.CostTier(records[len(records)-1])
	} else {
		tier = phasedTier(cost)
	}
	// A two-finder execution settles the spend its spawns measured onto its
	// invocation receipts; once every invocation of the bundle's current
	// execution settled, no agent-written record outranks that sum.
	current := readcommon.CostExecution(dir)
	for _, run := range spend.InvocationRuns(dir) {
		if run.Execution == current && run.Complete {
			return tier, dollar + spend.DisplayUSD(spend.FormatRat(run.USD))
		}
	}
	value, _ := cost.Get("est_usd")
	amount, known := readcommon.NumVal(value)
	if !known {
		return tier, unrecorded
	}
	return tier, dollar + jqTostring(readcommon.Round4(amount))
}

// phasedTier names the effort tier the phase records priced. A bundle that
// prices its launches per phase keeps no root record for the footer to read, so
// the tier comes from the rollup the footer already shows; launches across two
// tiers are not one claim and stay standard.
func phasedTier(cost *jq.Obj) string {
	byTier := readcommon.FieldOf(cost, "by_tier")
	priced := ""
	for _, name := range []string{"cheap", tierStandard, "deep"} {
		runs, ok := readcommon.NumVal(readcommon.FieldOf(readcommon.FieldOf(byTier, name), "runs"))
		if !ok || runs == 0 {
			continue
		}
		if priced != "" {
			return tierStandard
		}
		priced = name
	}
	if priced == "" {
		return tierStandard
	}
	return readcommon.EffortTier(priced)
}
