// Package reportcore is the report family's domain service: report, next,
// and show behind typed requests and responses.
package reportcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/approval"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	"github.com/stainless-code/verdict/internal/core/risk"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/provenance"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/validation"
)

const (
	statusAll         = "all"
	statusOpen        = "open"
	statusAddressed   = "addressed"
	kindInline        = "inline"
	kindSection       = "section"
	tierCritical      = "critical"
	tierImportant     = "important"
	tierInformational = "informational"
	codeCanceled      = "canceled"
	msgCanceled       = "canceled before report completed"
	codeBadCategory   = "bad-category"
	codeBadFlags      = "bad-flags"
	codeReportFailed  = "report-failed"
	prJSONSuffix      = "/PR.json"
	fullDiffSuffix    = "/full.diff"
	strTrue           = "true"
	strFalse          = "false"
	patchSuffix       = "/patch.json"
	liveAuto          = "auto"
	providerGitHub    = "github"
	providerGitLab    = "gitlab"
	newline           = "\n"
	quoteMark         = "\""
	slashSep          = "/"
	tabSep            = "\t"
	newMarker         = "NEW"
	nullPath          = "null"
	hunksTSVSuffix    = "/hunks.tsv"
	rolesTxtSuffix    = "/roles.txt"
	hashSpace         = "## "
	dashSpace         = "- "
)

type state struct {
	execution          *panelcore.Execution
	local              *readcommon.LocalReview
	truncation         *core.Truncation
	provenance         *core.ProvenanceReceipt
	req                *Request
	flags              Flags
	warnings           []string
	counts             core.ReportCounts
	cost               *jq.Obj
	receipts           []any
	mtd                *core.ReportMTD
	entries            []any
	ranked             []readcommon.Ranked
	view               []readcommon.Ranked
	policy             *config.RunState
	compliance         *config.ReadCompliance
	decisionCompliance *config.ReadCompliance
	specFailures       []core.SpecFailure
	specPoints         []specPoint
	approval           *core.ApprovalReceipt
	requiredGaps       []string
	panel              []any
	patch              any
	orgPack            *core.OrgPackInfo
	compSamePatch      *bool
	compare            *core.ReportCompare
	risk               *core.ReportRisk
	validation         *core.ValidationData
	judgements         []core.ValidationResult
	evidence           *evidenceState
	reviews            readcommon.StoredReceipts
	dir                string
	now                string
	headSHA            string
	baseSHA            string
	panelSrc           string
	specUnread         string
	compPosted         string
	// unfinished says why the latest reviewer did not finish, "" when it did.
	unfinished string
	// nothing says that there was nothing to review, "" when there was.
	nothing  string
	live     liveState
	nOpen    int
	nAllOpen int
	running  bool
	gate     bool
	liveGate bool
	compOK   bool
}

type liveState struct {
	status string
	err    string
	open   int
}

const (
	liveUnset         = "unset"
	liveFail          = "fail"
	livePass          = "pass"
	liveUnknown       = "unknown"
	liveUnknownStrict = "unknown-strict"
	liveSkip          = "skip"
	liveSkipExplicit  = "skip-explicit"
)

// Run loads the report dimensions and returns the typed response.
func Run(ctx context.Context, req *Request) (*Response, *core.RefusalError) {
	flags := normalizeFlags(req)
	if ref := validateReportFlags(&flags); ref != nil {
		return nil, ref
	}
	if err := ctx.Err(); err != nil {
		return nil, &core.RefusalError{Code: codeCanceled, Message: msgCanceled}
	}
	liveGate := flags.Check != "" || flags.Completeness || flags.Coverage != ""
	st := &state{
		req:      req,
		flags:    flags,
		warnings: append([]string{}, req.Warnings...),
		gate:     liveGate || flags.MaxRisk != "",
		liveGate: liveGate,
	}
	if err := loadState(ctx, st); err != nil {
		return nil, err
	}
	if ref := loadCompareState(st); ref != nil {
		return nil, ref
	}
	if ref := loadGatePolicy(ctx, st); ref != nil {
		return nil, ref
	}
	attachCostMTD(ctx, st)

	evaluateCompliance(st)
	st.approval = approval.Evaluate(st.entries, flags.Check, flags.Category, st.decisionCompliance,
		st.specFailures, st.evidenceInput())
	applyDisplayFloor(st)
	warnLensUsage(st)
	warnDeepValidation(st)
	warnEvidence(st)
	warnReproductions(st)
	runLiveProbe(ctx, st)
	return buildResponse(st), nil
}

func loadCompareState(st *state) *core.RefusalError {
	if !st.flags.CompareSet && st.flags.Compare == "" {
		return nil
	}
	return loadCompare(st)
}

func validateReportFlags(flags *Flags) *core.RefusalError {
	for _, ref := range []*core.RefusalError{
		validateCategory(flags.Category),
		validateTier(flags.Check),
		validateMaxRisk(flags.MaxRisk),
	} {
		if ref != nil {
			return ref
		}
	}
	return nil
}

func loadGatePolicy(ctx context.Context, st *state) *core.RefusalError {
	if ref := loadRunPolicy(st); ref != nil {
		return ref
	}
	if st.flags.Coverage == "" {
		return nil
	}
	if ref := readcommon.CheckLocalGate(ctx, st.req.Commander, st.req.RepoRootPath(), st.dir); ref != nil {
		return ref
	}
	if review, ok := readcommon.ReadLocalReview(ctx, st.req.Commander, st.req.RepoRootPath(), st.dir); ok {
		st.local = &review
	}
	return nil
}

func normalizeFlags(req *Request) Flags {
	flags := req.Flags
	flags.Status = orDefault(flags.Status, statusAll)
	flags.Kind = orDefault(flags.Kind, statusAll)
	flags.Live = orDefault(flags.Live, liveAuto)
	return flags
}

func validateCategory(category string) *core.RefusalError {
	if category == "" || core.ValidCategory(category) {
		return nil
	}
	return &core.RefusalError{
		Code: codeBadCategory,
		Message: core.Msgf("report: unknown category '%s' (want %s)",
			category, strings.Join(core.CategoryValues, "|")),
	}
}

func validateTier(tier string) *core.RefusalError {
	if tier == "" || core.ValidTier(tier) {
		return nil
	}
	return &core.RefusalError{
		Code: codeBadFlags,
		Message: core.Msgf("gate: unknown gate tier '%s' (want %s)",
			tier, strings.Join(core.TierValues, "|")),
	}
}

func validateMaxRisk(level string) *core.RefusalError {
	if level == "" || risk.ValidLevel(level) {
		return nil
	}
	return &core.RefusalError{
		Code: codeBadFlags,
		Message: core.Msgf("gate: unknown --max-risk level '%s' (want %s)",
			level, strings.Join(risk.Levels(), "|")),
	}
}

func orDefault(v, dflt string) string {
	if v == "" {
		return dflt
	}
	return v
}

func (st *state) warn(msg string) {
	st.warnings = append(st.warnings, msg)
	st.req.Warn(msg)
}

func (st *state) withWarnings(ref *core.RefusalError) *core.RefusalError {
	ref.Warnings = st.warnings
	return ref
}

// noteUnfinished keeps in mind that the latest reviewer did not finish. A gate
// says no for it in a line of its own, and a report shows what was recorded
// before.
func (st *state) noteUnfinished() {
	unfinished := readcommon.ReviewUnfinished(st.dir)
	if unfinished == nil {
		return
	}
	st.unfinished, st.running = unfinished.Why(), unfinished.Running()
	if !st.gate {
		st.warn("the latest review did not finish and is not in this report: " + st.unfinished)
	}
}

// nameUnfinished says why no review is recorded yet, where that is the reason.
func (st *state) nameUnfinished(ref *core.RefusalError) *core.RefusalError {
	if st.unfinished != "" && ref.Code == readcommon.CodeMissingFindings {
		ref.Message = core.Msgf("no review of this bundle is recorded, and the latest one cannot be: the reviewer did not finish: %s",
			st.unfinished)
		return ref
	}
	if ref.Code != readcommon.CodeMissingFindings {
		return ref
	}
	if left := panelcore.NoReviewLeft(st.dir); left != nil {
		left.Code = ref.Code
		left.Message = core.Msgf("no review of this bundle is recorded: %s", core.Trusted(left.Message))
		return left
	}
	return ref
}

func loadState(ctx context.Context, st *state) *core.RefusalError {
	dir, ref := readcommon.ResolveBundleDir(st.req.RepoRootPath(), st.req.Pr)
	if ref != nil {
		return st.withWarnings(ref)
	}
	st.dir = dir
	st.noteUnfinished()
	entries, err := readcommon.LoadFindings(st.dir)
	if err != nil {
		return st.withWarnings(st.nameUnfinished(loadRefusal(err)))
	}
	if err := readcommon.ValidateOverridesAt(st.req.OverridesDir); err != nil {
		return st.withWarnings(loadRefusal(err))
	}
	st.now = st.req.TimeUTC()
	st.entries = entries
	st.headSHA, st.baseSHA = bundleHeads(st.dir)
	st.reviews = readcommon.ReadStoredReceipts(st.dir, risk.CoverageIdentity(st.dir, st.headSHA))
	st.panel, st.panelSrc = bundlePanel(st.dir)
	if ref := loadStatePatch(ctx, st); ref != nil {
		return st.withWarnings(ref)
	}
	st.ranked = readcommon.Rank(filterCategory(readcommon.VisibleFindings(st.entries), st.flags.Category), st.flags.Status, st.flags.Kind)
	st.nOpen = readcommon.CountStatus(st.ranked, statusOpen)
	st.nAllOpen = readcommon.CountOpen(readcommon.VisibleFindings(entries))
	st.counts = storeCounts(readcommon.VisibleFindings(entries))
	withholdCounts(st)
	st.counts.Clean = len(readcommon.VisibleFindings(entries)) == 0
	st.nothing = readcommon.NothingReviewedNote(st.dir)
	st.counts.CheckedFiles = countNonEmpty(strings.Split(st.checkedFiles(), newline))
	loadStateCost(st)
	loadStateCompleteness(ctx, st)
	loadStateOrgPack(st)
	loadStateProvenance(st)
	loadStateRisk(st)
	loadStateValidation(st)
	loadStateEvidence(st)
	execution := panelcore.CheckExecution(st.dir, nil)
	st.execution = execution
	execution.Stamp(st.entries)
	execution.ApplyEvidence(st.currentEvidenceReceipt())
	loadStateSpec(st)
	return nil
}

func loadStatePatch(ctx context.Context, st *state) *core.RefusalError {
	if !isRegular(st.dir + patchSuffix) {
		return nil
	}
	patch, ref := bundlePatch(st.dir)
	if ref != nil {
		return ref
	}
	st.patch = patch
	return markPatchStatus(ctx, st)
}

func loadStateRisk(st *state) {
	if !st.flags.Risk && st.flags.MaxRisk == "" {
		return
	}
	covKey := risk.CoverageIdentity(st.dir, st.headSHA)
	st.risk = risk.EvaluateBundle(st.dir, st.headSHA, covKey, st.entries, st.flags.MaxRisk)
	if st.flags.Risk {
		st.risk.Score = risk.Score(st.dir, st.entries)
	}
}

func loadStateValidation(st *state) {
	if !st.flags.Validation {
		return
	}
	if data := storedValidation(st); data != nil {
		st.validation = data
		if !st.req.JSONOnly {
			st.loadStoredValidationRows(data)
		}
		return
	}
	file, hash, ref := validation.Load(st.dir, st.headSHA, st.entries)
	if ref != nil {
		st.warn("validation artifact unreadable (" + ref.Message + ") — degrading cleanly")
		return
	}
	if file == nil {
		st.warn("validation artifact absent (" + validation.FileName + " not found in bundle)")
		return
	}
	st.judgements = file.Results
	policy := validation.PolicyFromConfig(nil)
	st.validation = &core.ValidationData{
		Hash: &hash, Counts: validation.Tally(file, st.entries), Mode: policy.Mode, Floors: policy.Floors,
	}
}

// storedValidation is the validation the judged review recorded, nil when that
// review recorded none.
func storedValidation(st *state) *core.ValidationData {
	judged := st.reviews.Judged()
	if judged == nil {
		return nil
	}
	raw, err := jq.CappedFile(st.dir+judged.Suffix, jq.MaxPRBytes)
	if err != nil {
		return nil
	}
	var receipt core.Record
	if err := json.Unmarshal(raw, &receipt); err != nil || receipt.ValidationMode == "" {
		return nil
	}
	return &core.ValidationData{
		Hash: receipt.ValidationHash, Counts: receipt.ValidationCounts,
		Mode: receipt.ValidationMode, Floors: receipt.RigorFloors,
	}
}

func loadRefusal(err error) *core.RefusalError {
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		return ref
	}
	return &core.RefusalError{Code: "internal", Message: core.Msgf("%v", err)}
}

func loadStateCost(st *state) {
	if !st.flags.Cost {
		return
	}
	res := readcommon.CostRollup(st.dir)
	for _, w := range res.Warns {
		st.warn(w)
	}
	st.cost = res.Cost
	st.receipts = res.Receipts
}

func attachCostMTD(ctx context.Context, st *state) {
	if !st.flags.Cost {
		return
	}
	attachMTD(ctx, st)
}

func attachMTD(ctx context.Context, st *state) {
	mtd := monthToDate(ctx, st)
	if mtd == nil {
		return
	}
	if st.cost == nil {
		st.cost = jq.NewObj()
	}
	st.cost.Set("mtd", mtdWire(mtd))
	st.mtd = mtd
}

func mtdWire(mtd *core.ReportMTD) *jq.Obj {
	o := jq.NewObj("month", mtd.Month)
	if mtd.KnownUSD != nil {
		o.Set("known_usd", *mtd.KnownUSD)
	}
	if mtd.RepositoryUSD != nil {
		o.Set("repository_usd", *mtd.RepositoryUSD)
	}
	o.Set("known_count", mtd.KnownCount)
	o.Set("unknown_count", mtd.UnknownCount)
	if mtd.MonthlyCapUSD != nil {
		o.Set("monthly_cap_usd", *mtd.MonthlyCapUSD)
	}
	if mtd.RemainingUSD != nil {
		o.Set("remaining_usd", *mtd.RemainingUSD)
	}
	if mtd.MonthlyRepoCap != nil {
		o.Set("monthly_repo_cap", *mtd.MonthlyRepoCap)
	}
	if mtd.MonthlyPersonalCap != nil {
		o.Set("monthly_personal_cap", *mtd.MonthlyPersonalCap)
	}
	return o
}

func loadStateCompleteness(ctx context.Context, st *state) {
	if !st.flags.Completeness {
		return
	}
	var patchVerified bool
	st.compSamePatch, patchVerified, st.compOK, st.compPosted = completeness(ctx, st.commander(), st.dir, st.headSHA, st.baseSHA)
	if !patchVerified {
		st.warn("patch identity unavailable — completeness compares heads")
	}
}

func loadStateOrgPack(st *state) {
	pin := provenance.OrgPackFromBundle(st.dir)
	if pin.Repo == "" {
		return
	}
	path := pin.Path
	if path == "" {
		path = "."
	}
	st.orgPack = &core.OrgPackInfo{
		Repo: pin.Repo, Ref: pin.Ref, Path: path,
		SHA: pin.SHA, Hash: pin.Hash, Name: pin.Name, Version: pin.Version,
	}
}

func loadStateProvenance(st *state) {
	if !st.flags.Provenance {
		return
	}
	rec, exists, err := provenance.ReadReceipt(st.dir)
	if err != nil {
		st.warn(fmt.Sprintf("provenance receipt malformed (%v) — degrading cleanly", err))
		st.provenance = provenance.EmptyReceipt()
		return
	}
	if !exists {
		st.warn("provenance receipt absent (" + provenance.ReceiptFile + " not found in bundle)")
		st.provenance = provenance.EmptyReceipt()
		return
	}
	st.provenance = rec
}

func storeCounts(entries []any) core.ReportCounts {
	return core.ReportCounts{
		Inline:     countKind(entries, kindInline),
		Section:    countKind(entries, kindSection),
		Anchored:   countInlineAnchored(entries),
		Unanchored: countInlineLoose(entries),
		ByCategory: core.CategoryCounts(entries),
		BySource:   readcommon.SourceCounts(entries),
	}
}

func filterCategory(entries []any, category string) []any {
	if category == "" {
		return entries
	}
	kept := make([]any, 0, len(entries))
	for _, e := range entries {
		if core.CategoryOf(e) == category {
			kept = append(kept, e)
		}
	}
	return kept
}

func countKind(entries []any, kind string) int {
	return countWhere(entries, func(e any) bool { return readcommon.KindOf(e) == kind })
}

func countInlineAnchored(entries []any) int {
	return countWhere(entries, func(e any) bool { return inlineAnchored(e, true) })
}

func countInlineLoose(entries []any) int {
	return countWhere(entries, func(e any) bool { return inlineAnchored(e, false) })
}

func countWhere(entries []any, match func(any) bool) int {
	n := 0
	for _, e := range entries {
		if match(e) {
			n++
		}
	}
	return n
}

func inlineAnchored(e any, want bool) bool {
	m, ok := e.(*jq.Obj)
	if !ok || m == nil {
		return false
	}
	if readcommon.KindOf(e) != kindInline {
		return false
	}
	anchored, _ := m.Get("anchored")
	return (anchored == true) == want
}

func bundleHeads(dir string) (head, base string) {
	if isRegular(dir + prJSONSuffix) {
		return readcommon.PrField(dir, "head_sha"), readcommon.PrField(dir, "base_sha")
	}
	if isRegular(dir + "/source.json") {
		return readcommon.JSONStr(dir+"/source.json", "head_sha"), readcommon.JSONStr(dir+"/source.json", "base_sha")
	}
	return "", ""
}

func bundlePanel(dir string) ([]any, string) {
	path := dir + "/panel"
	if !isRegular(path) {
		return nil, ""
	}
	raw, err := readFile(path)
	if err != nil {
		return nil, ""
	}
	var members []any
	for line := range strings.SplitSeq(string(raw), newline) {
		if line == "" {
			continue
		}
		members = append(members, line)
	}
	return members, "panel"
}

func bundlePatch(dir string) (any, *core.RefusalError) {
	raw, err := readFile(dir + patchSuffix)
	if err != nil {
		return nil, corruptPatch(dir)
	}
	doc, err := jq.DecodeOrdered(raw)
	if err != nil {
		return nil, corruptPatch(dir)
	}
	return doc, nil
}

func corruptPatch(dir string) *core.RefusalError {
	return &core.RefusalError{
		Code:    "corrupt-store",
		Message: core.Msgf("patch store %s/patch.json is unreadable (re-run post to rebuild, or restore the file)", dir),
	}
}

func (st *state) loadStoredValidationRows(data *core.ValidationData) {
	file, hash, ref := validation.Load(st.dir, st.headSHA, st.entries)
	switch {
	case ref != nil:
		st.warn("validation artifact unreadable (" + ref.Message + ") — the table lists no per-finding results")
	case file == nil:
		return
	case data.Hash == nil || *data.Hash != hash:
		st.warn("validation artifact differs from the recorded pass — the table lists no per-finding results")
	default:
		st.judgements = file.Results
	}
}

func warnReproductions(st *state) {
	for _, warning := range readcommon.ReproductionWarnings(st.dir, st.entries) {
		st.warn(warning)
	}
}
