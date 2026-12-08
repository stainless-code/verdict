package recordcore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/coverage"
	packcore "github.com/stainless-code/verdict/internal/core/pack"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/identity"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/provenance"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// Run executes `record <owner/repo> <pr|local-slug>`: bundle gates, the
// shared merge, the record artifact, and the findings report. It never
// writes stdout/stderr or exits; human lines stream through the runtime
// progress observer, stores go through the shared atomic path, and the
// envelope inputs come back in the response for the adapter to render.
//
//nolint:revive // the gate order is the service contract
func Run(ctx context.Context, req *Request) (*Response, *core.RefusalError) {
	st := &svc{req: req, warnings: append([]string{}, req.Warnings...)}
	if err := ctx.Err(); err != nil {
		return nil, &core.RefusalError{Code: codeCanceled, Message: "canceled before record completed"}
	}
	dir, prov, headFull, now, ref := st.bundle()
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	check, ref := st.checkInputs(dir)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	st.check = &check.Summary
	st.addCheckWarnings(check)
	st.addEvidenceWarnings(check.evidenceReceipt())
	if ref := reviewRefusal(check, false); ref != nil {
		return nil, st.withWarnings(ref)
	}
	snap, ref := controls.Gate(dir, readcommon.BundleBase(dir, st.store))
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	if ref := packcore.CheckLock(snap); ref != nil {
		return nil, st.withWarnings(ref)
	}
	st.controls = snap
	if rs, ref := st.verifyRunState(dir); ref != nil {
		return nil, st.withWarnings(ref)
	} else {
		st.run = rs
		st.warnLensUsage(dir, rs)
		st.warnDeepValidation(dir, rs)
	}
	if ref := reviewRefusal(check, strictRecord(st.req, snap)); ref != nil {
		return nil, st.withWarnings(ref)
	}
	review, ref := st.loadInputs(ctx, dir)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	res, names, ref := st.mergeAndName(ctx, dir, prov, headFull, review)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	st.warnCostModels(dir, names)
	if st.req.DryRun {
		return st.dryRun(dir, prov, now, &res), nil
	}
	return st.finalize(ctx, dir, prov, headFull, now, &res)
}

// verifyRunState binds the bundle to its typed evidence through the
// same integrity check post enforces: a deleted or tampered run bundle
// refuses controls-stale instead of silently degrading to no policy.
// Record is not a binding action, so a bare bundle with no typed evidence
// warns and proceeds; a run.json an older verdict
// wrote refuses bundle-outdated.
func (st *svc) verifyRunState(dir string) (*config.RunState, *core.RefusalError) {
	rs, ref := config.VerifyRunState(dir)
	if ref != nil {
		return nil, ref
	}
	if rs == nil {
		st.addWarning("run bundle has no typed evidence (pre-typed bundle?) — recording without repository policy checks")
		return nil, nil
	}
	return rs, nil
}

// warnLensUsage preserves incomplete, over-cap, and unbound lens evidence
// as visible warnings on a record that stays available: record never
// certifies compliance, and silence is reported as unknown, not zero.
func (st *svc) warnLensUsage(dir string, rs *config.RunState) {
	usage := config.ReadLensUsage(rs, dir)
	for _, violation := range usage.Violations() {
		st.addWarning("profile lens evidence: " + violation.Detail)
	}
}

// warnDeepValidation surfaces each deep group's receipt standing on a record
// that stays available: record never certifies validation it cannot read.
func (st *svc) warnDeepValidation(dir string, rs *config.RunState) {
	head := ""
	if st.store != nil {
		head = st.store.Head()
	}
	for _, gap := range verifycore.DeepGaps(rs, dir, head, st.req.RepoRootPath()) {
		st.addWarning(gap)
	}
}

func (st *svc) checkInputs(dir string) (CheckResult, *core.RefusalError) {
	raw, err := readAgentFile(dir + reviewSuffix)
	if err != nil {
		if ref, ok := errors.AsType[*core.RefusalError](err); ok {
			return CheckResult{}, ref
		}
		return CheckResult{}, &core.RefusalError{Code: codeMissingReviewFile, Message: core.Msgf(msgReviewMissing, dir+"/review.json")}
	}
	// The receipt is bound to these bytes: re-reading the file after the merge
	// would stamp a review the decision never saw.
	st.reviewSHA = sha256Hex(raw)
	st.normalized, st.repairs = NormalizeReview(raw)
	res, ref := checkNormalized(dir, st.normalized, st.repairs)
	if ref != nil {
		return CheckResult{}, ref
	}
	return res, nil
}

func (st *svc) addCheckWarnings(check CheckResult) {
	for _, p := range check.Problems {
		if p.Level == core.ProblemLevelWarning {
			st.addWarning(p.Path + ": " + p.Message)
		}
	}
}

// addEvidenceWarnings prints one warning per evidence gap, bounded, with a
// count when the bundle carries more. Record never refuses on insufficient
// evidence: the receipt withholds the approval, so the operator reads every gap
// and the findings still record.
func (st *svc) addEvidenceWarnings(ev *core.EvidenceReceipt) {
	if ev == nil {
		return
	}
	for i, gap := range ev.Gaps {
		if i >= evidenceWarnCap {
			st.addWarning(fmt.Sprintf("%s+%d more gap(s) — see record.json evidence.gaps",
				evidencePrefix, ev.GapCount()-evidenceWarnCap))
			return
		}
		st.addWarning(evidencePrefix + strings.TrimPrefix(gap, panelcore.ExecutionEvidencePrefix))
	}
}

func (st *svc) addWarning(msg string) {
	if slices.Contains(st.warnings, msg) {
		return
	}
	st.warnings = append(st.warnings, msg)
	if st.req.Runtime != nil && st.req.Progress != nil {
		st.req.Progress.Warn(msg)
	}
}

// CodeBadReviewInput is the shared refusal code for a review the
// published checker refuses. Run reuses it, so their verdicts agree.
const CodeBadReviewInput = codeBadReviewInput

// ReviewRefusal turns one checker result into the typed problem-list refusal.
// Record and run both call it, so neither can fork the problem vocabulary.
// ReviewRefusal refuses a document the shape check rejects. The evidence half
// of the check is not this refusal's: a review can be perfectly shaped and
// still lack evidence, and that gap is `review-insufficient`, which record
// records without refusing. Errors - EvidenceErrors is therefore the shape
// count, and EvidenceProblems never reach the problem list here.
func ReviewRefusal(check CheckResult, strict bool) *core.RefusalError {
	problems := make([]core.Problem, len(check.Problems))
	copy(problems, check.Problems)
	for i := range problems {
		if problems[i].Level == core.ProblemLevelWarning && strict {
			problems[i].Level = core.ProblemLevelError
		}
	}
	shapeErrors := check.ShapeErrors()
	if shapeErrors == 0 && (!strict || check.Warnings == 0) {
		return nil
	}
	total := shapeErrors + check.Warnings
	return &core.RefusalError{
		Code:              CodeBadReviewInput,
		Message:           core.Msgf("review.json has %d problem(s); fix every one, then re-run", total),
		Problems:          problems,
		ProblemsTruncated: check.Truncated,
	}
}

func reviewRefusal(check CheckResult, strict bool) *core.RefusalError {
	return ReviewRefusal(check, strict)
}

// strictRecord decides whether warnings refuse the run: the --strict flag,
// the fetch-time strict_input snapshot, or REVIEW_STRICT_INPUT=1 in the
// record request's own environment. The environment leg matters because the
// snapshot only captures fetch time, while CLI record, dry run, MCP, and SDK
// callers all carry their runtime env into this request.
func strictRecord(req *Request, snap *controls.Snapshot) bool {
	if req.Strict {
		return true
	}
	if snap.StrictInput() {
		return true
	}
	return runtimeStrictInput(req.Runtime)
}

// runtimeStrictInput mirrors the fetch-time REVIEW_STRICT_INPUT reading: a
// blank value leaves the snapshot in charge, any other value wins, and only
// "1" promotes.
func runtimeStrictInput(rt *core.Runtime) bool {
	if rt == nil {
		return false
	}
	raw, ok := rt.Env["REVIEW_STRICT_INPUT"]
	return ok && strings.TrimSpace(raw) == "1"
}

func (st *svc) bundle() (dir, prov, headFull, now string, ref *core.RefusalError) {
	req := st.req
	dir, ref = readcommon.ResolveWritableBundleDir(req.RepoRootPath(), req.Pr)
	if ref != nil {
		return "", "", "", "", ref
	}
	st.store = readcommon.OpenBundle(dir)
	if prov, ref = resolveProvider(dir, st.store); ref != nil {
		return "", "", "", "", ref
	}
	if ref = checkBundleFiles(dir, prov); ref != nil {
		return "", "", "", "", ref
	}
	if !req.DryRun {
		if err := EnsureStore(dir); err != nil {
			return "", "", "", "", recordFailed(err)
		}
	}
	return dir, prov, resolveHead(dir, st.store, prov), req.TimeUTC(), nil
}

func (st *svc) loadInputs(ctx context.Context, dir string) (*jq.Obj, *core.RefusalError) {
	if ref := st.checkLocalFresh(ctx, dir); ref != nil {
		return nil, ref
	}

	if st.req.DryRun {
		raw, err := noblock.ReadFile(dir + diffSuffix)
		if err != nil {
			return nil, &core.RefusalError{Code: codeMissingDiff, Message: core.Msgf(msgMissingDiff, dir)}
		}
		st.hunkRows = hunks.Parse(string(raw))
	} else if err := EnsureHunksSnapshot(st.runtime(), dir); err != nil {
		return nil, refusalOrFailed(err)
	}
	review, err := LoadReviewBytes(st.normalized)
	if err != nil {
		return nil, refusalOrFailed(err)
	}
	return review, nil
}

// checkoutRoot is the checkout a local bundle's freshness check reads: the
// reviewed repository root, or the caller-named checkout when the bundle lives
// elsewhere (verdict demo). A remote bundle never reaches it.
func (st *svc) checkoutRoot() string {
	if st.req.RepoLayerRoot != "" {
		return st.req.RepoLayerRoot
	}
	return st.req.RepoRootPath()
}

func (st *svc) checkLocalFresh(ctx context.Context, dir string) *core.RefusalError {
	ref := readcommon.CheckLocalFresh(ctx, st.identityCommander(), st.checkoutRoot(), dir)
	if ref == nil {
		return nil
	}
	if ctx.Err() != nil {
		return st.withWarnings(&core.RefusalError{Code: codeCanceled, Message: "canceled before record completed"})
	}
	return st.withWarnings(ref)
}

// mergeAndName merges the review and then applies the cost-name plan validated
// before it. Planning comes first so a missing panel, a contradiction, or an
// unpriceable shape refuses while the bundle is untouched: a refused record
// leaves no findings behind for a later `fix` to consume. Applying writes
// nothing on a dry run. The returned pass is what the warning scan skips: a
// planned file's nameless entries are the repair message's, in both modes.
func (st *svc) mergeAndName(
	ctx context.Context, dir, prov, headFull string, review *jq.Obj,
) (MergeResult, *costNamePass, *core.RefusalError) {
	names, ref := st.planCostNames(dir)
	if ref != nil {
		return MergeResult{}, nil, ref
	}
	res, ref := st.merge(ctx, dir, prov, headFull, review)
	if ref != nil {
		return MergeResult{}, nil, ref
	}
	if ref := st.applyCostNames(names); ref != nil {
		return MergeResult{}, nil, ref
	}
	return res, names, nil
}

func (st *svc) merge(ctx context.Context, dir, prov, headFull string, review *jq.Obj) (MergeResult, *core.RefusalError) {
	req := st.req
	rt := st.runtime()
	res, err := Merge(ctx, &rt, &MergeParams{
		Dir:             dir,
		Prov:            prov,
		HeadFull:        headFull,
		Review:          review,
		Root:            req.RootPath(),
		RepoRoot:        req.RepoRootPath(),
		FindingsFile:    dir + "/findings.json",
		Effective:       req.Effective,
		Forces:          req.Forces,
		Repo:            req.Repo,
		Pr:              req.Pr,
		Cmd:             recordCommand,
		DryRun:          st.req.DryRun,
		Controls:        st.controls,
		Run:             st.run,
		HunkRows:        st.hunkRows,
		InputChecked:    true,
		RequireCoverage: st.req.Flags.RequireCoverage,
	})
	if err != nil {
		return MergeResult{}, refusalOrFailed(err)
	}
	return res, nil
}

func refusalOrFailed(err error) *core.RefusalError {
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		return ref
	}
	return recordFailed(err)
}

type svc struct {
	req        *Request
	controls   *controls.Snapshot
	run        *config.RunState
	check      *core.CheckSummary
	store      *readcommon.Bundle
	reviewSHA  string
	normalized []byte
	repairs    []Problem
	hunkRows   []hunks.Hunk
	warnings   []string
}

func (st *svc) runtime() core.Runtime {
	var rt core.Runtime
	if st.req.Runtime != nil {
		rt = *st.req.Runtime
	}
	rt.Progress = warnCollector{inner: rt.Progress, warnings: &st.warnings}
	return rt
}

type warnCollector struct {
	inner    core.Progress
	warnings *[]string
}

func (w warnCollector) Human(line string) {
	if w.inner != nil {
		w.inner.Human(line)
	}
}

func (w warnCollector) Warn(msg string) {
	*w.warnings = append(*w.warnings, msg)
	if w.inner != nil {
		w.inner.Warn(msg)
	}
}

func (w warnCollector) Diag(line string) {
	if w.inner != nil {
		w.inner.Diag(line)
	}
}

func (st *svc) withWarnings(ref *core.RefusalError) *core.RefusalError {
	ref.Warnings = st.warnings
	return ref
}

func recordFailed(err error) *core.RefusalError {
	return &core.RefusalError{Code: codeRecordFailed, Message: core.Msgf("record failed: %v", err)}
}

// identityCommander returns the injected command runner for patch identity
// recomputation, or nil when the request carries none: without a runner the
// algorithm claim cannot be recomputed, so git-kind identities stay
// unstamped instead of trusted.
func (st *svc) identityCommander() core.Commander {
	if st.req == nil || st.req.Runtime == nil {
		return nil
	}
	return st.req.Commander
}

func (st *svc) finalize(ctx context.Context, dir, prov, headFull, now string, res *MergeResult) (*Response, *core.RefusalError) {
	nOpen := CountStatus(res.Entries, statusOpen)
	nDeferred := CountStatus(res.Entries, "deferred")
	nAddressed := CountStatus(res.Entries, "addressed")
	toolVersion, promptsHash, model := provenance.Triple(st.req.RootPath(), dir)
	record := &core.Record{
		SchemaVersion:   "1",
		Status:          prov,
		Head:            headFull,
		DiffSHA256:      res.Evidence.DiffSHA256,
		ReviewSHA256:    st.reviewSHA,
		RecordedAt:      now,
		Findings:        len(res.Entries),
		Open:            nOpen,
		Verification:    res.Verification,
		Confidence:      intOrNil(res.Confidence),
		ConfidenceRaw:   res.Confidence,
		SecuritySummary: strOrNil(res.Security),
		Risk:            res.Risk,
		ToolVersion:     toolVersion,
		PromptsHash:     promptsHash,
		Model:           modelOrNil(model),
		Author:          authorStamp(dir),
		ReviewModels:    reviewModels(dir),
		Repairs:         repairList(st.repairs),
		Coverage:        res.Coverage.Receipt(),
		ChunkCoverage:   res.Coverage.ChunkReceipt(),
		Approval:        res.Approval,
		Evidence:        res.Evidence,
		SpecChecks:      res.SpecChecks,
		Receipts:        res.Receipts,
	}
	if res.Validation != nil {
		record.ValidationHash = res.Validation.Hash
		record.ValidationCounts = res.Validation.Counts
		record.ValidationMode = res.Validation.Mode
		record.RigorFloors = res.Validation.Floors
	}
	base := readcommon.BundleBase(dir, st.store)
	if ident, ok := identity.Verify(ctx, st.identityCommander(), dir, identityHead(dir, prov, st.store), base); ok {
		record.PatchID, record.PatchIDKind = ident.PatchID, ident.PatchIDKind
	}
	if err := atomic.WriteFile(dir+"/record.json", []byte(jq.PrettyOrdered(record.Wire()))); err != nil {
		return nil, st.withWarnings(&core.RefusalError{
			Code: codeRecordFailed, Message: core.Msgf("could not write %s/record.json: %v", dir, err),
		})
	}
	// The receipt above is already durable: a prior-coverage.json write
	// failure must not fail a committed record, so it warns instead of
	// refusing. The stale prior is then discarded, because the next
	// incremental round must grade against the full hunks rather than credit
	// ranges this record could not save.
	if err := coverage.PersistPrior(dir, res.Coverage); err != nil {
		st.addWarning(discardPriorWarning(dir, err))
	}
	// Only a local bundle has nowhere to post: a PR bundle was just not posted.
	posting, next := "post stays refused (no PR target)",
		"report or triage the local bundle; post stays refused (no PR target)"
	if prov != providerLocal {
		posting, next = "nothing was posted", "report or triage the bundle; nothing was posted"
	}
	if st.req.Runtime != nil {
		st.req.Human(strings.TrimSuffix(fmt.Sprintf(msgRecorded, dir, nOpen, dir, posting), "\n"))
	}
	return &Response{
		Repo: st.req.Repo,
		Pr:   st.req.Pr,
		At:   now,
		Body: res.Body,
		Data: &core.RecordData{
			Dir:             dir,
			Anchors:         core.AnchorsSummary{Kept: res.NKept, Moved: res.NMoved},
			Findings:        core.RecordFindings{Open: nOpen, Deferred: nDeferred, Addressed: nAddressed, File: res.FindingsFile},
			Verification:    res.Verification,
			Confidence:      intOrNil(res.Confidence),
			ConfidenceRaw:   res.Confidence,
			SecuritySummary: strOrNil(res.Security),
			Risk:            res.Risk,
			Approval:        res.Approval,
			Evidence:        res.Evidence,
			SpecChecks:      res.SpecChecks,
			Receipts:        res.Receipts,
			Items:           typedItems(res.Entries),
			ItemsRaw:        EnvelopeItems(res.Entries),
		},
		Warnings: st.warnings,
		Next:     next,
	}, nil
}

func (st *svc) dryRun(dir, prov, now string, res *MergeResult) *Response {
	nOpen := CountStatus(res.Entries, statusOpen)
	nDeferred := CountStatus(res.Entries, "deferred")
	nAddressed := CountStatus(res.Entries, "addressed")
	dry := &core.RecordData{
		Dir:             dir,
		Anchors:         core.AnchorsSummary{Kept: res.NKept, Moved: res.NMoved},
		Findings:        core.RecordFindings{Open: nOpen, Deferred: nDeferred, Addressed: nAddressed},
		Verification:    res.Verification,
		Confidence:      intOrNil(res.Confidence),
		ConfidenceRaw:   res.Confidence,
		SecuritySummary: strOrNil(res.Security),
		Risk:            res.Risk,
		Items:           typedItems(res.Entries),
		ItemsRaw:        EnvelopeItems(res.Entries),
		DryRun:          true,
		Check:           st.check,
		Approval:        res.Approval,
		Evidence:        res.Evidence,
		SpecChecks:      res.SpecChecks,
		Receipts:        res.Receipts,
		Normalized:      normalizedObject(st.normalized),
		Repairs:         repairList(st.repairs),
	}
	next := "re-run without --dry-run to record; fix every problem first"
	if prov == providerGitHub {
		next = "fix every problem, then post it with verdict post, or re-run without --dry-run to keep it local"
	}
	return &Response{
		Repo:     st.req.Repo,
		Pr:       st.req.Pr,
		At:       now,
		Data:     dry,
		Body:     res.Body,
		Warnings: st.warnings,
		Next:     next,
	}
}

func normalizedObject(raw []byte) any {
	doc, err := jq.DecodeOrdered(raw)
	if err != nil {
		return nil
	}
	return doc
}

// discardPriorWarning describes a failed prior write and the discard that
// follows it: the record stands, and the next incremental round grades against
// the full hunks with no prior credit. A prior the discard could not remove is
// named too, since that stale file is what the next round would trust.
func discardPriorWarning(dir string, err error) string {
	msg := fmt.Sprintf(msgPriorDiscarded, dir, err)
	if cerr := coverage.ClearPrior(dir); cerr != nil {
		msg += fmt.Sprintf("; the stale prior could not be discarded: %v", cerr)
	}
	return msg
}

func repairList(problems []Problem) []core.Repair {
	if len(problems) == 0 {
		return nil
	}
	out := make([]core.Repair, 0, len(problems))
	for _, p := range problems {
		out = append(out, core.Repair{Code: p.Code, Path: p.Path})
	}
	return out
}

func intOrNil(v any) *int {
	if v == nil {
		return nil
	}
	if n, ok := jq.IntOf(v); ok {
		return &n
	}
	return nil
}

func strOrNil(v any) *string {
	if v == nil {
		return nil
	}
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

func modelOrNil(model string) *string {
	if model == "" {
		return nil
	}
	return &model
}

func typedItems(entries []any) []core.FindingItem {
	items := make([]core.FindingItem, 0, len(entries))
	for _, e := range entries {
		m, ok := e.(*jq.Obj)
		if !ok || m == nil {
			continue
		}
		sv, _ := m.Get("sig")
		tv, _ := m.Get("status")
		av, _ := m.Get("anchored")
		items = append(items, core.FindingItem{
			Sig:      jq.StrOf(sv),
			Status:   jq.StrOf(tv),
			Anchored: av,
			Locator:  readcommon.Locator(m),
		})
	}
	return items
}

func resolveProvider(dir string, store *readcommon.Bundle) (string, *core.RefusalError) {
	if readcommon.IsLocalBundleDir(dir) || readcommon.IsCorpusBundleDir(dir) {
		return providerLocal, nil
	}
	if prov := store.Provider(); prov != "" {
		return prov, nil
	}
	// A GitHub fetch writes the host's own PR record, which names no provider;
	// its head is what says the record was read at all.
	if store.Head() != "" {
		return providerGitHub, nil
	}
	return "", &core.RefusalError{Code: codeNotLocal, Message: msgNotLocal}
}

func checkBundleFiles(dir, prov string) *core.RefusalError {
	files := []struct {
		path string
		code string
		hint string
	}{
		{dir + reviewSuffix, codeMissingReviewFile, "agent must write " + msgReviewShape},
		{dir + diffSuffix, "missing-diff", "run fetch-local / fetch --provider first"},
	}
	for _, f := range files {
		if !exists(f.path) {
			return &core.RefusalError{Code: f.code, Message: core.Msgf("missing %s (%s)", f.path, f.hint)}
		}
	}
	source := dir + prSuffix
	hint := "run fetch --provider first"
	if prov == providerLocal {
		source = dir + sourceSuffix
		hint = "run fetch-local first"
	}
	if !exists(source) {
		return &core.RefusalError{Code: "missing-source", Message: core.Msgf("missing %s (%s)", source, hint)}
	}
	return nil
}

// identityHead resolves the head the fetch wrote into identity.json: the
// local source record head (empty for a dirty worktree) or the PR record
// head. resolveHead's "dirty"/"unknown" display defaults never match a
// written identity, so they cannot verify here.
func identityHead(dir, prov string, store *readcommon.Bundle) string {
	if prov == providerLocal {
		return readcommon.JSONStr(dir+sourceSuffix, "head_sha")
	}
	if store == nil {
		store = readcommon.OpenBundle(dir)
	}
	return store.Head()
}

func resolveHead(dir string, store *readcommon.Bundle, prov string) string {
	if prov == providerLocal {
		if headFull := readcommon.JSONStr(dir+sourceSuffix, "head_sha"); headFull != "" {
			return headFull
		}
		return headDirty
	}
	if headFull := store.Head(); headFull != "" {
		return headFull
	}
	return headUnknown
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
