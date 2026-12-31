// Package recordcore is the record domain service: the typed record call
// and the validate_and_merge engine the post verb shares.
package recordcore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/approval"
	"github.com/stainless-code/verdict/internal/core/coverage"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	"github.com/stainless-code/verdict/internal/core/reviewdoc"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/diagram"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/overrides"
	"github.com/stainless-code/verdict/internal/provenance"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storepath"
)

const recordCommand = "record"

// MergeParams carries one shared merge invocation for the record and post
// verbs.
type MergeParams struct { //nolint:govet // field grouping documents the merge contract
	Dir      string
	Prov     string
	HeadFull string
	Review   *jq.Obj
	// ReviewRaw is the review file's bytes as the caller read them.
	ReviewRaw []byte
	Root      string
	RepoRoot  string
	Banners   []string
	DryRun    bool
	// NoPersist writes nothing: no findings file, no knowledge-base stage.
	NoPersist    bool
	MinSeverity  string
	FindingsFile string
	Effective    core.Effective
	Forces       *core.GlobalForces
	Repo         string
	Pr           string
	Cmd          string
	Controls     *controls.Snapshot
	Run          *config.RunState
	HunkRows     []hunks.Hunk
	InputChecked bool
	// RequireCoverage refuses absent or partial diff coverage.
	RequireCoverage bool
	// BodyOnlyAnchors sends every finding to the body instead of an inline anchor.
	BodyOnlyAnchors bool
	// RequireRigor carries post's --require-rigor floors into the shared merge.
	RequireRigor []string
}

// MergeResult carries the shared merge outputs both verbs need.
type MergeResult struct { //nolint:govet // field order is the published property order
	Approval     *core.ApprovalReceipt
	Evidence     *core.EvidenceReceipt
	Verification *core.PanelSummary
	SpecChecks   []core.SpecCheck
	Receipts     []core.Receipt
	Validation   *ValidationResult
	RenderInput  *reviewdoc.RenderInput
	Body         string
	Diagram      diagram.Status
	Entries      []any
	Kept         []any
	KeptSigs     []string
	NKept        int
	NMoved       int
	HunkN        int
	Marker       string
	Dir          string
	FindingsFile string
	Confidence   any
	Security     any
	Risk         *core.RiskClaim
	Coverage     *coverage.Summary
	Warnings     []string
}

func (in *MergeParams) repoRootPath() string {
	if in.RepoRoot == "" {
		return "."
	}
	return in.RepoRoot
}

// Merge runs the shared validate_and_merge core.
func Merge(ctx context.Context, rt *core.Runtime, in *MergeParams) (MergeResult, error) {
	if in.Controls == nil {
		return MergeResult{}, &core.RefusalError{Code: controls.CodeUnavailable, Message: "merge needs a controls snapshot"}
	}
	st := &state{
		review:          in.Review,
		forces:          in.Forces,
		progress:        rt.Progress,
		effective:       in.Effective,
		cmd:             in.Cmd,
		repo:            in.Repo,
		pr:              in.Pr,
		env:             rt.Env,
		now:             rt.TimeUTC(),
		findingsFile:    in.FindingsFile,
		dir:             in.Dir,
		reviewRaw:       in.ReviewRaw,
		root:            in.Root,
		repoRoot:        in.repoRootPath(),
		headFull:        in.HeadFull,
		headShort:       readcommon.ShortSHA(in.HeadFull),
		prov:            in.Prov,
		dryRun:          in.DryRun,
		noPersist:       in.NoPersist,
		controls:        in.Controls,
		run:             in.Run,
		minSeverity:     in.MinSeverity,
		hunkRows:        in.HunkRows,
		inputChecked:    in.InputChecked,
		requireCoverage: in.RequireCoverage,
		requireRigor:    in.RequireRigor,
		bodyOnlyAnchors: in.BodyOnlyAnchors,
	}
	st.readCode(ctx, rt.Commander)
	st.readTree = func() (string, string, error) {
		return verifycore.GradedTree(ctx, rt.Commander, st.repoRoot, st.dir, st.prov == providerLocal, st.headFull)
	}
	panel, err := st.loadPanel(in)
	if err != nil {
		return MergeResult{}, agentRefusal(err)
	}
	execution := panelcore.CheckExecution(st.dir, in.Review)
	evidence := st.checkBundleEvidence()
	if err := st.validateAndMerge(); err != nil {
		return MergeResult{}, err
	}
	st.captureReproductions()
	verification := st.executionPanel(execution, panel)
	execution.Stamp(st.entries)
	evidence.addExecutionProblem(execution)
	st.evidence = evidence.result()
	if err := st.persistMerged(); err != nil {
		return MergeResult{}, err
	}
	reportFindings(st)
	if st.hunkN == 0 {
		st.warn("no hunks indexed — anchors unchecked, everything kept")
	}
	var compliance *config.ReadCompliance
	if st.run != nil && st.run.Resolved != nil {
		captured := config.EvaluateReadCompliance(st.run, in.HeadFull, approval.Views(st.entries))
		compliance = &captured
	}
	decision := approval.Evaluate(st.entries, "", "", compliance,
		reviewdoc.SpecFailures(in.Review), approval.Evidence{Receipt: st.evidence})
	specChecks := st.gradedPoints(in.Review)
	renderIn := st.buildRenderInput(in.Review, decision, verification, specChecks, in.Banners)
	curated := st.applyFooter(AppendCoverageLine(reviewdoc.Render(renderIn), st.coverage))
	st.setMarker(curated)
	return MergeResult{
		Body:         curated,
		RenderInput:  renderIn,
		Approval:     decision,
		Evidence:     st.evidence,
		SpecChecks:   specChecks,
		Receipts:     reviewdoc.ReceiptsTyped(in.Review),
		Verification: verification,
		Validation:   st.validation,
		Diagram:      st.diagramStatus(),
		Entries:      st.entries,
		Kept:         st.kept,
		KeptSigs:     st.keptSigs,
		NKept:        st.nKept,
		NMoved:       st.nMoved,
		HunkN:        st.hunkN,
		Marker:       st.marker,
		Dir:          st.dir,
		FindingsFile: st.findingsFile,
		Confidence:   st.confidence,
		Security:     st.security,
		Risk:         st.risk,
		Coverage:     st.coverage,
		Warnings:     st.warnings,
	}, nil
}

// gradedPoints are what the reviewers said about the points of the issue. An
// issue with points and no grade keeps an empty list, so a reader can tell
// "nobody graded them" from "an older version did not store them".
func (st *state) gradedPoints(review *jq.Obj) []core.SpecCheck {
	checks := reviewdoc.SpecChecksTyped(review)
	if len(checks) == 0 && (st.evidence == nil || st.evidence.Spec.Total == 0) {
		return nil
	}
	return checks
}

func (st *state) buildRenderInput(
	review *jq.Obj,
	decision *core.ApprovalReceipt,
	verification *core.PanelSummary,
	specChecks []core.SpecCheck,
	banners []string,
) *reviewdoc.RenderInput {
	baseURL := ""
	if provenance.EvidenceLinkable(st.dir, st.headFull) == core.FlagOn {
		baseURL = provenance.EvidenceBaseURL(st.dir, st.repo)
	}
	return &reviewdoc.RenderInput{
		Review:       review,
		Approval:     decision,
		Evidence:     st.evidence,
		Verification: verification,
		Risk:         st.risk,
		Entries:      st.entries,
		Kept:         settledRenderFindings(st.entries, st.kept, st.keptSigs),
		Moved:        settledRenderFindings(st.entries, st.moved, st.movedSigs),
		SpecChecks:   specChecks,
		SpecSources:  specSources(st.dir),
		Banners:      append([]string{}, banners...),
		Basis:        provenance.FormatBasisLine(review, st.entries, st.now),
		Security:     jq.StrOf(st.security),
		BaseURL:      baseURL,
		HeadFull:     st.headFull,
		Now:          st.now,
		BundleMeta:   reviewdoc.LoadBundleMeta(st.dir, st.headFull),
		Topology:     st.topologyBlock(),
		Diagram:      st.diagramBlock(),
		FixPrompt:    st.effective.PublishFixPrompt == core.FlagOn,
	}
}

func (st *state) diagramBlock() string {
	return st.diagram.Block()
}

func (st *state) diagramStatus() diagram.Status {
	return st.diagram.Status()
}

func (st *state) topologyBlock() string {
	if !st.effective.StructuralTopology() {
		return ""
	}
	b := diagram.LoadBundle(st.dir)
	if !diagram.Large(b, overrides.At(st.controls.OverridesDir())) {
		return ""
	}
	return diagram.Block(b, st.pr)
}

func indexEntriesBySig(entries []any) map[string]*jq.Obj {
	bySig := make(map[string]*jq.Obj, len(entries))
	for _, entry := range entries {
		m, ok := entry.(*jq.Obj)
		if !ok || m == nil {
			continue
		}
		if s, ok := sigString(m); ok && s != "" {
			bySig[s] = m
		}
	}
	return bySig
}

func settledRenderFindings(entries, raw []any, sigs []string) []any {
	bySig := indexEntriesBySig(entries)
	out := make([]any, 0, len(raw))
	for i, item := range raw {
		if m, ok := item.(*jq.Obj); ok && m != nil {
			out = append(out, mergeRenderFinding(m, sigAt(sigs, i), bySig))
		}
	}
	return out
}

func mergeRenderFinding(raw *jq.Obj, sig string, bySig map[string]*jq.Obj) *jq.Obj {
	base := raw.Clone()
	if settled, ok := bySig[sig]; ok {
		base = settled.Clone()
		for _, k := range []string{fieldLine, fieldSide, fieldAnchored, fieldStartLine, fieldDropReason} {
			if v, has := raw.Get(k); has && v != nil {
				base.Set(k, v)
			} else {
				base.Delete(k)
			}
		}
	}
	return base
}

func sigAt(sigs []string, i int) string {
	if i < len(sigs) {
		return sigs[i]
	}
	return ""
}

func reportFindings(st *state) {
	line := core.Msgf("» findings: %d sigs -> %s", len(st.entries), st.findingsFile)
	if st.dryRun && st.cmd == recordCommand {
		line = core.Msgf("» findings: %d sigs (dry run — no findings file written)", len(st.entries))
	}
	st.human(line)
	for _, e := range st.entries {
		m, ok := e.(*jq.Obj)
		if !ok || m == nil {
			continue
		}
		st.human(core.Msgf("  [%s] %s", jq.Interp(readcommon.FieldOf(m, "status")), readcommon.FindingLine(m)))
	}
}

// IsBundleReview reports whether path is the bundle's own review.json
// rather than an operator-named path.
func IsBundleReview(dir, path string) bool {
	own := dir + reviewSuffix
	if absPath(path) == absPath(own) {
		return true
	}
	ownInfo, ownErr := os.Stat(own)
	info, err := os.Stat(path)
	return ownErr == nil && err == nil && os.SameFile(ownInfo, info)
}

// InBundle reports whether path leads to a file of the bundle, however it is
// spelled: its review.json, or what a round of the reviewer left.
func InBundle(dir, path string) bool {
	if IsBundleReview(dir, path) {
		return true
	}
	root, rootErr := filepath.EvalSymlinks(absPath(dir))
	file, err := filepath.EvalSymlinks(absPath(path))
	if rootErr != nil || err != nil {
		return false
	}
	rel, err := filepath.Rel(root, file)
	return err == nil && filepath.IsLocal(rel)
}

// SameReview reports whether raw is a copy of the bundle's review.json.
func SameReview(dir string, raw []byte) bool {
	own, err := readAgentFile(dir + reviewSuffix)
	return err == nil && raw != nil && bytes.Equal(own, raw)
}

func absPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return abs
}

// LoadReview reads and gates the review.json at path under the agent-input cap.
func LoadReview(dir, path string) (review *jq.Obj, raw []byte, err error) {
	read := readOperatorAgentFile
	if IsBundleReview(dir, path) {
		read = readAgentFile
	}
	raw, err = read(path)
	if err != nil {
		if ref := agentRefusal(err); ref != nil {
			return nil, nil, ref
		}
		return nil, nil, &core.RefusalError{Code: codeMissingReviewFile, Message: core.Msgf(msgReviewMissing, path)}
	}
	review, err = LoadReviewBytes(raw)
	if err != nil {
		return nil, nil, err
	}
	return review, raw, nil
}

// LoadReviewBytes decodes one already-read review.json document after
// normalizing it.
func LoadReviewBytes(reviewRaw []byte) (*jq.Obj, error) {
	normalized, _ := NormalizeReview(reviewRaw)
	reviewDoc, err := jq.DecodeOrdered(normalized)
	if err != nil {
		return nil, &core.RefusalError{Code: codeBadReviewInput, Message: msgBadReviewJSON}
	}
	review, ok := reviewDoc.(*jq.Obj)
	if !ok {
		return nil, &core.RefusalError{Code: codeBadReviewSchema, Message: msgReviewNotObject}
	}
	reviewdoc.Prepare(review)
	return review, nil
}

// EnsureStore backfills the store marker when absent.
func EnsureStore(dir string) error {
	if exists(dir + "/store.json") {
		return nil
	}
	return atomic.WriteFile(dir+"/store.json", []byte("{\n  \"schema_version\": \"1\"\n}\n"))
}

// EnsureHunksSnapshot rebuilds the hunk index from full.diff when the
// fetch-time snapshot is missing, warning that validation is best-effort.
func EnsureHunksSnapshot(rt core.Runtime, dir string) error {
	if exists(dir + "/hunks.tsv") {
		return nil
	}
	rt.Warn(fmt.Sprintf(msgHunksRebuild, dir))
	raw, err := noblock.ReadFile(dir + "/full.diff")
	if err != nil {
		return &core.RefusalError{Code: "missing-diff", Message: core.Msgf(msgMissingDiff, dir)}
	}
	return atomic.WriteFile(dir+"/hunks.tsv", []byte(hunks.Snapshot(string(raw))))
}

// CountStatus counts entries with status.
func CountStatus(entries []any, status string) int {
	n := 0
	for _, e := range entries {
		if m, ok := e.(*jq.Obj); ok {
			if s, _ := m.Get(fieldStatus); s == status {
				n++
			}
		}
	}
	return n
}

// ReadOptional reads an optional input file; ok is false when missing or
// unreadable.
func ReadOptional(path string) ([]byte, bool) {
	raw, err := noblock.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return raw, true
}

const maxAgentBytes = 32 << 20

func readAgentFile(path string) ([]byte, error) {
	f, err := noblock.OpenRegular(path)
	if err != nil {
		return nil, jq.Sealed("read agent file", err)
	}
	return readAgentHandle(f, path)
}

func readOperatorAgentFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, jq.Sealed("read agent file", err)
	}
	return readAgentHandle(f, path)
}

func readAgentHandle(f *os.File, path string) ([]byte, error) {
	defer func() { _ = f.Close() }()
	if fi, statErr := f.Stat(); statErr == nil && fi.Size() > maxAgentBytes {
		return nil, agentCapRefusal(path)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxAgentBytes+1))
	if err != nil {
		return nil, jq.Sealed("read agent file", err)
	}
	if len(raw) > maxAgentBytes {
		return nil, agentCapRefusal(path)
	}
	return raw, nil
}

func agentCapRefusal(path string) error {
	return &core.RefusalError{Code: codeBadReviewInput, Message: core.Msgf("%s"+
		" exceeds the 32 MiB agent-input cap (shrink the review, then re-run)", path)}
}

func agentRefusal(err error) error {
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		return ref
	}
	return nil
}

func removeDerivedSnapshot(st *state) {
	if st.dryRun {
		return
	}
	if st.anchorHunks != st.dir+"/hunks.tsv" {
		removeBestEffort(st.anchorHunks)
	}
}

func removeBestEffort(path string) {
	_ = storepath.Remove(path)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

var markerRe = regexp.MustCompile(`(?m)^> (✅|ℹ️|⚠️|⛔|\[!IMPORTANT\]|\[!CAUTION\])`)

func (st *state) loadPanel(in *MergeParams) (*panelcore.File, error) {
	file, warnings, err := panelcore.Load(in.Dir, readcommon.OpenBundle(in.Dir).Reviewed(), panelcore.Findings(in.Review))
	for _, warning := range warnings {
		st.warn(warning)
	}
	return file, agentRefusal(err)
}

func (st *state) applyPanel(file *panelcore.File) *core.PanelSummary {
	summary, warnings := panelcore.Apply(st.entries, file)
	for _, warning := range warnings {
		st.warn(warning)
	}
	return summary
}

func (st *state) persistMerged() error {
	if st.persistsFindings() {
		if err := writeFindings(st); err != nil {
			return err
		}
		st.kb.CommitStaged(st.findingsFile, st.now)
	}
	return nil
}

func (st *state) executionPanel(execution *panelcore.Execution, file *panelcore.File) *core.PanelSummary {
	if !execution.Active {
		return st.applyPanel(file)
	}
	return execution.Attach(panelcore.Summarize(st.entries))
}

func (st *state) persistsFindings() bool {
	return !st.noPersist && (!st.dryRun || st.cmd != recordCommand)
}
