package recordcore

import (
	"fmt"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/approval"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	"github.com/stainless-code/verdict/internal/core/reviewdoc"
	"github.com/stainless-code/verdict/internal/diagram"
	"github.com/stainless-code/verdict/internal/evidence"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	hunkIndexSuffix   = "/hunks.tsv"
	contextTextSuffix = "/context.txt"
	specRole          = "spec"
	evidenceWarnCap   = 5
	evidencePrefix    = "evidence: "
	verificationKey   = "verification"
	receiptsPath      = "$.receipts"

	findingsQuotePath = "$.findings[%d].quote"
	receiptHunkPath   = "$.receipts[%d].hunk"
	receiptQuotePath  = "$.receipts[%d].quote"
	specItemPath      = "$.spec_checks[%d].item"
	specEvidencePath  = "$.spec_checks[%d].evidence.path"
	specQuotePath     = "$.spec_checks[%d].evidence.quote"
)

const (
	msgEvidenceDrift         = "hunks.tsv disagrees with full.diff (hunk-index-drift); receipts were checked against the diff"
	msgQuoteMismatch         = "finding %d quote does not match full.diff at %s:%d (%s)"
	msgQuoteOnNoLine         = " — quote matches no line in %s"
	msgQuoteOnLine           = " — quote matches %s:%d, cited %d"
	msgQuoteNearestOf        = " (nearest of %d matches)"
	msgQuoteNotCheckable     = "finding %d at %s:%d cannot be checked from the bundle (%s)"
	msgReceiptUnknown        = "receipt hunk %q is not a changed hunk in hunks.tsv"
	msgReceiptMismatch       = "receipt for %s quotes text that hunk does not carry (%s)"
	msgReceiptLarge          = "receipt for %s quotes more than %d lines"
	msgReceiptsUnkeyable     = "full.diff carries changed hunks but none of their paths can be keyed (a path holds a tab or newline)"
	msgSpecItemUnknown       = "spec check item %q is not an item in context.txt"
	msgSpecMarkerAmbiguous   = "spec check item %q matches several spec items without their markers"
	msgSpecGoalAmbiguous     = "spec check item %q matches several spec goals at this length"
	msgSpecNotCode           = "spec check for %q cites %s, which is test output rather than code"
	msgSpecNotInDiff         = "spec check for %q cites %s, which is not a path in full.diff"
	msgSpecAmbiguous         = "spec check for %q cites %s, which matches more than one path in full.diff"
	msgSpecMismatch          = "spec check for %q cites %s:%d, but the quote does not match full.diff"
	msgSpecNoEvidenceAllowed = "spec check for %q is %s, which has no diff line to quote, so it must carry no evidence"

	fixQuoteMismatch  = "copy an exact line from that hunk of full.diff, or delete the finding"
	fixQuoteAnchor    = "anchor the finding to the changed line in full.diff that introduces the defect, and quote that line"
	fixReceiptUnknown = "copy one row from hunks.tsv verbatim"
	fixReceiptQuote   = "quote one exact line from that hunk"
	fixReceiptKeys    = "re-fetch the bundle so full.diff carries keyable paths"
	fixSpecItem       = "quote one bullet, numbered line or table row from the spec verbatim"
	fixSpecMarker     = "copy the item with its original list or checklist marker"
	fixSpecGoal       = "copy the full goal from context.txt"
	fixSpecEvidence   = "cite a path changed in full.diff and quote the exact line from it"
	fixSpecNoEvidence = `delete the row's "evidence" object and say why in "note"`
)

func (st *state) checkBundleEvidence() *evidencePass {
	pass := collectEvidence(st.dir, st.review, st.effective.AnchoredDiagram())
	st.diagram = pass.diagram
	for _, quote := range pass.quotes {
		if quote.Translation != "" {
			st.warn(quote.Translation)
		}
	}
	return pass
}

type evidenceOutcome struct {
	receipt  *core.EvidenceReceipt
	problems []Problem
}

func collectEvidence(dir string, review *jq.Obj, diagrams bool) *evidencePass {
	pass := newEvidencePass(dir, review)
	pass.classifyGating()
	pass.checkQuotes()
	pass.checkReceipts()
	pass.checkSpec()
	if diagrams {
		pass.checkDiagram()
	}
	return pass
}

func (p *evidencePass) addExecutionProblem(execution *panelcore.Execution) {
	if problem := execution.EvidenceProblem(); problem != nil {
		p.problems = slices.Insert(p.problems, 0, *problem)
	}
}

func phaseEvidenceOf(dir string, normalized []byte, discovery bool) evidenceOutcome {
	doc, err := jq.DecodeOrdered(normalized)
	if err != nil {
		return evidenceOutcome{}
	}
	review, ok := doc.(*jq.Obj)
	if !ok {
		return evidenceOutcome{}
	}
	var execution *panelcore.Execution
	if !discovery {
		execution = panelcore.CheckExecution(dir, review)
	}
	pass := collectEvidence(dir, review, false)
	if execution != nil {
		pass.addExecutionProblem(execution)
	}
	return evidenceOutcome{receipt: pass.result(), problems: pass.problems}
}

type evidencePass struct {
	review    *jq.Obj
	idx       *evidence.DiffIndex
	run       *config.RunState
	spec      *evidence.SpecCoverage
	gating    []bool
	quotes    []core.EvidenceQuote
	problems  []Problem
	dir       string
	head      string
	sha       string
	diagram   diagram.Result
	receipts  evidence.ReceiptCoverage
	drift     bool
	unkeyable bool
}

func newEvidencePass(dir string, review *jq.Obj) *evidencePass {
	diff, err := noblock.ReadFile(dir + diffSuffix)
	pass := &evidencePass{
		review: review,
		dir:    dir,
		head:   bundleCheckHead(dir),
		run:    bundleRunState(dir),
		idx:    evidence.IndexDiff(diff),
	}
	if err == nil {
		pass.sha = sha256Hex(diff)
	}
	pass.drift = err == nil && hunkIndexDrift(dir, diff)
	return pass
}

func bundleRunState(dir string) *config.RunState {
	rs, found, err := config.ReadRunState(dir)
	if err != nil || !found {
		return nil
	}
	return rs
}

func hunkIndexDrift(dir string, diff []byte) bool {
	rows, err := hunks.Load(dir)
	if err != nil || len(rows) == 0 {
		return false
	}
	return evidence.HasHunkIndexDrift(diff, rows)
}

func (p *evidencePass) classifyGating() {
	findings := reviewdoc.Findings(p.review)
	p.gating = make([]bool, len(findings))
	named := p.clauseNamed(findings)
	withheld := newWithheldFindings(p.dir, p.review)
	limit := core.TierRank(approval.DefaultApprovalTier)
	for i, item := range findings {
		m, ok := item.(*jq.Obj)
		if !ok || m == nil {
			continue
		}
		severity, _ := m.Get(fieldSeverity)
		gates := core.TierRank(severity) <= limit && !withheld.covers(m)
		p.gating[i] = gates || named[findingViewKey(m)]
	}
}

func (p *evidencePass) clauseNamed(findings []any) map[string]bool {
	if p.run == nil || p.run.Resolved == nil {
		return nil
	}
	views := make([]config.FindingView, 0, len(findings))
	for _, item := range findings {
		if m, ok := item.(*jq.Obj); ok && m != nil {
			views = append(views, findingViewOf(m))
		}
	}
	blockers := config.CheckCompliance(p.run.Resolved, p.run.Root.Clauses, views)
	named := make(map[string]bool, len(blockers))
	for i := range blockers {
		named[findingViewKeyOf(&blockers[i].Finding)] = true
	}
	return named
}

func findingViewOf(m *jq.Obj) config.FindingView {
	path, _ := m.Get(fieldPath)
	category, _ := m.Get(fieldCategory)
	severity, _ := m.Get(fieldSeverity)
	return config.FindingView{
		Path:     jq.R(path),
		Category: jq.R(category),
		Severity: jq.R(severity),
		Status:   statusOpen,
	}
}

func findingViewKey(m *jq.Obj) string {
	view := findingViewOf(m)
	return findingViewKeyOf(&view)
}

func findingViewKeyOf(view *config.FindingView) string {
	return view.Path + "\x00" + view.Category + "\x00" + view.Severity + "\x00" + view.Status
}

func (p *evidencePass) checkQuotes() {
	findings := reviewdoc.Findings(p.review)
	p.quotes = make([]core.EvidenceQuote, 0, len(findings))
	for i, item := range findings {
		m, ok := item.(*jq.Obj)
		if !ok || m == nil {
			continue
		}
		p.checkOneQuote(i, m)
	}
}

func (p *evidencePass) checkOneQuote(index int, m *jq.Obj) {
	req := findingQuoteRequest(m)
	res := evidence.MatchQuote(p.idx, req)
	m.Set(verificationKey, jq.NewObj(fieldQuote, res.Status))
	quote := core.EvidenceQuote{
		Path:   req.Path,
		Side:   req.Side,
		Status: res.Status,
		Reason: res.Reason,
		Line:   req.Line,
	}
	if res.Translated {
		lo, hi := translatedAnchor(req, res)
		quote.Line = hi
		m.Set(fieldLine, hi)
		if req.StartLine > 0 {
			m.Set(fieldStartLine, lo)
			quote.Translation = fmt.Sprintf("%sfinding %d translated full.diff lines %d-%d to %s:%d-%d (%s)",
				evidencePrefix, index+1, req.StartLine, req.Line, req.Path, lo, hi, req.Side)
		} else {
			quote.Translation = fmt.Sprintf("%sfinding %d translated full.diff line %d to %s:%d (%s)",
				evidencePrefix, index+1, req.Line, req.Path, hi, req.Side)
		}
	}
	p.quotes = append(p.quotes, quote)
	if res.Verified() {
		return
	}
	p.add(fmt.Sprintf(findingsQuotePath, index), core.QuoteProblemCode(res.Reason),
		p.quoteLevel(index, res), p.quoteMessage(index, m, req, res), quoteFix(res.Reason))
}

func findingQuoteRequest(m *jq.Obj) evidence.QuoteRequest {
	path, _ := m.Get(fieldPath)
	side, _ := m.Get(fieldSide)
	quote, _ := m.Get(fieldQuote)
	return evidence.QuoteRequest{
		Path:      jq.R(path),
		Side:      canonicalSide(jq.R(side)),
		Quote:     jq.R(quote),
		Line:      intField(m, fieldLine),
		StartLine: intField(m, fieldStartLine),
	}
}

func translatedAnchor(req evidence.QuoteRequest, res evidence.QuoteResult) (lo, hi int) {
	if req.StartLine > 0 {
		return res.MatchFrom, res.MatchTo
	}
	return res.MatchFrom, res.MatchFrom
}

func (p *evidencePass) quoteMessage(
	index int, m *jq.Obj, req evidence.QuoteRequest, res evidence.QuoteResult,
) string {
	format := msgQuoteNotCheckable
	if core.QuoteProblemCode(res.Reason) == core.ProblemCodeQuoteMismatch {
		format = msgQuoteMismatch
	}
	msg := fmt.Sprintf(format, index+1, req.Path, req.Line, res.Reason)
	if unknownSide(m) {
		return msg
	}
	return msg + QuoteWhereabouts(p.idx, req, res.Reason, req.Path)
}

func unknownSide(m *jq.Obj) bool {
	side, _ := m.Get(fieldSide)
	return side != nil && side != evidence.SideRight && side != evidence.SideLeft
}

// QuoteWhereabouts ends the message of a quote refused for its text or its
// line with the cited side's answer: the nearest line that carries the quote,
// or that no line does. Every other reason, and a citation that cannot be
// searched, gets nothing. shown is the path as the caller's message prints it.
func QuoteWhereabouts(idx *evidence.DiffIndex, req evidence.QuoteRequest, reason, shown string) string {
	if reason != evidence.ReasonTextDiffers && reason != evidence.ReasonLineNotInBundle {
		return ""
	}
	loc, searched := evidence.LocateQuote(idx, req)
	if !searched {
		return ""
	}
	if loc.Matches == 0 {
		return fmt.Sprintf(msgQuoteOnNoLine, shown)
	}
	where := fmt.Sprintf(msgQuoteOnLine, shown, loc.Nearest, req.Line)
	if loc.Matches == 1 {
		return where
	}
	return where + fmt.Sprintf(msgQuoteNearestOf, loc.Matches)
}

func quoteFix(reason string) string {
	if core.QuoteProblemCode(reason) == core.ProblemCodeQuoteMismatch {
		return fixQuoteMismatch
	}
	return fixQuoteAnchor
}

func (p *evidencePass) gatingLevel(index int) string {
	if index < len(p.gating) && p.gating[index] {
		return core.ProblemLevelError
	}
	return core.ProblemLevelWarning
}

func (p *evidencePass) quoteLevel(index int, res evidence.QuoteResult) string {
	if res.Reason == evidence.ReasonPathNotInBundle {
		return core.ProblemLevelWarning
	}
	return p.gatingLevel(index)
}

func canonicalSide(side string) string {
	if side == evidence.SideLeft {
		return evidence.SideLeft
	}
	return evidence.SideRight
}

func intField(m *jq.Obj, key string) int {
	value, _ := m.Get(key)
	n, _ := jq.IntOf(value)
	return n
}

func (p *evidencePass) checkReceipts() {
	rows := reviewdoc.ReceiptsTyped(p.review)
	inputs := make([]evidence.ReceiptInput, len(rows))
	for i := range rows {
		inputs[i] = evidence.ReceiptInput{Hunk: rows[i].Hunk, Quote: rows[i].Quote}
	}
	p.receipts = evidence.VerifyReceipts(p.idx, inputs, readcommon.Generated)
	p.receiptProblems()
	p.unkeyableDiffProblem()
}

func (p *evidencePass) unkeyableDiffProblem() {
	if p.idx.HunkCount() == 0 || p.receipts.Total > 0 || p.receipts.Exempt > 0 {
		return
	}
	p.unkeyable = true
	p.add(receiptsPath, core.ProblemCodeReceiptMissing, core.ProblemLevelError, msgReceiptsUnkeyable, fixReceiptKeys)
}

func (p *evidencePass) receiptProblems() {
	level := p.receiptLevel()
	for _, key := range p.receipts.Missing {
		problem := core.ReceiptMissingProblem(key)
		p.add(problem.Path, problem.Code, level, problem.Message, problem.Fix)
	}
	for i := range p.receipts.Checks {
		p.receiptProblem(&p.receipts.Checks[i])
	}
}

func (p *evidencePass) receiptLevel() string {
	if p.needsReceipts() {
		return core.ProblemLevelError
	}
	return core.ProblemLevelWarning
}

func (p *evidencePass) needsReceipts() bool {
	return !p.anyGating() && !reviewdoc.HasSpecFailure(p.review)
}

func (p *evidencePass) anyGating() bool {
	for _, gating := range p.gating {
		if gating {
			return true
		}
	}
	return false
}

func (p *evidencePass) receiptProblem(check *evidence.ReceiptCheck) {
	level := p.receiptLevel()
	if check.Matched || check.Reason == "" {
		return
	}
	if check.DuplicateMismatch {
		level = core.ProblemLevelWarning
	}
	switch check.Reason {
	case evidence.ReasonReceiptHunkUnknown:
		p.add(fmt.Sprintf(receiptHunkPath, check.Index), core.ProblemCodeReceiptHunkUnknown, level,
			fmt.Sprintf(msgReceiptUnknown, check.Hunk), fixReceiptUnknown)
	case evidence.ReasonQuoteTooLarge:
		p.add(fmt.Sprintf(receiptQuotePath, check.Index), core.ProblemCodeReceiptMismatch, level,
			fmt.Sprintf(msgReceiptLarge, check.Hunk, evidence.MaxQuoteLines), fixReceiptQuote)
	default:
		p.add(fmt.Sprintf(receiptQuotePath, check.Index), core.ProblemCodeReceiptMismatch, level,
			fmt.Sprintf(msgReceiptMismatch, check.Hunk, check.Reason), fixReceiptQuote)
	}
}

func (p *evidencePass) checkDiagram() {
	if p.review == nil {
		return
	}
	raw, has := p.review.Get(fieldDiagram)
	if !has || raw == nil {
		return
	}
	m, ok := raw.(*jq.Obj)
	if !ok {
		p.diagram = diagram.Unreadable()
		return
	}
	p.diagram = diagram.Settle(p.idx, diagramRequest(m))
}

func diagramRequest(m *jq.Obj) *core.ReviewDiagram {
	req := &core.ReviewDiagram{Type: objString(m, fieldType), Title: objString(m, fieldTitle)}
	for _, item := range objArray(m, fieldNodes) {
		el := asObj(item)
		req.Nodes = append(req.Nodes, core.DiagramNode{
			ID: objString(el, fieldID), Label: objString(el, fieldLabel), Evidence: diagramEvidence(el),
		})
	}
	for _, item := range objArray(m, fieldEdges) {
		el := asObj(item)
		req.Edges = append(req.Edges, core.DiagramEdge{
			From: objString(el, fieldFrom), To: objString(el, fieldTo),
			Label: objString(el, fieldLabel), Evidence: diagramEvidence(el),
		})
	}
	return req
}

func diagramEvidence(el *jq.Obj) core.SpecEvidence {
	anchor := asObj(objGet(el, fieldEvidence))
	ev := core.SpecEvidence{Path: objString(anchor, fieldPath), Quote: objString(anchor, fieldQuote)}
	if line, ok := jq.IntOf(objGet(anchor, fieldLine)); ok {
		ev.Line = line
	}
	return ev
}

func asObj(v any) *jq.Obj {
	if m, ok := v.(*jq.Obj); ok {
		return m
	}
	return nil
}

func objGet(m *jq.Obj, key string) any {
	if m == nil {
		return nil
	}
	v, _ := m.Get(key)
	return v
}

func objString(m *jq.Obj, key string) string {
	if s, ok := objGet(m, key).(string); ok {
		return s
	}
	return ""
}

func objArray(m *jq.Obj, key string) []any {
	if items, ok := objGet(m, key).([]any); ok {
		return items
	}
	return nil
}

func (p *evidencePass) checkSpec() {
	blocks := specBlocks(p.dir)
	if len(blocks) == 0 {
		return
	}
	items := evidence.EnumerateSpecItems(blocks)
	rows := reviewdoc.SpecChecksTyped(p.review)
	inputs := make([]evidence.SpecCheckInput, len(rows))
	for i := range rows {
		inputs[i] = evidence.SpecCheckInput{
			Item:         rows[i].Item,
			Status:       rows[i].Status,
			EvidencePath: rows[i].Evidence.Path,
			Quote:        rows[i].Evidence.Quote,
			Line:         rows[i].Evidence.Line,
		}
	}
	cov := evidence.VerifySpecChecks(p.idx, items, inputs, p.coverageMin())
	p.spec = &cov
	p.specProblems(&cov)
}

func (p *evidencePass) specProblems(cov *evidence.SpecCoverage) {
	for i := range cov.Checks {
		p.specProblem(&cov.Checks[i])
		p.specUnmetProblem(&cov.Checks[i])
	}
	for i, item := range cov.Missing {
		problem := core.SpecCheckMissingProblem(i+1, item.CitationText())
		p.add(problem.Path, problem.Code, problem.Level, problem.Message, problem.Fix)
	}
}

func (p *evidencePass) specUnmetProblem(check *evidence.SpecCheckResult) {
	if !check.Valid || check.Status != evidence.SpecStatusUnmet {
		return
	}
	problem := core.SpecCheckUnmetProblem(check.Index, check.Item)
	p.add(problem.Path, problem.Code, problem.Level, problem.Message, problem.Fix)
}

func (p *evidencePass) specProblem(check *evidence.SpecCheckResult) {
	if check.Valid {
		return
	}
	switch check.Reason {
	case evidence.ReasonSpecItemUnknown:
		p.add(fmt.Sprintf(specItemPath, check.Index), core.ProblemCodeSpecItemUnknown,
			core.ProblemLevelError, fmt.Sprintf(msgSpecItemUnknown, check.Item), fixSpecItem)
	case evidence.ReasonSpecAmbiguousMarker:
		p.add(fmt.Sprintf(specItemPath, check.Index), core.ProblemCodeSpecItemUnknown,
			core.ProblemLevelError, fmt.Sprintf(msgSpecMarkerAmbiguous, check.Item), fixSpecMarker)
	case evidence.ReasonSpecAmbiguousGoal:
		p.add(fmt.Sprintf(specItemPath, check.Index), core.ProblemCodeSpecItemUnknown,
			core.ProblemLevelError, fmt.Sprintf(msgSpecGoalAmbiguous, check.Item), fixSpecGoal)
	case evidence.ReasonSpecEvidenceNotCode:
		p.add(fmt.Sprintf(specEvidencePath, check.Index), core.ProblemCodeSpecEvidenceNotCode,
			core.ProblemLevelError, p.specNotCodeMessage(check), fixSpecEvidence)
	case evidence.ReasonSpecEvidenceUnexpected:
		p.add(fmt.Sprintf(specEvidencePath, check.Index), core.ProblemCodeSpecEvidenceMismatch,
			core.ProblemLevelError, fmt.Sprintf(msgSpecNoEvidenceAllowed, check.Item, check.Status), fixSpecNoEvidence)
	default:
		p.add(fmt.Sprintf(specQuotePath, check.Index), core.ProblemCodeSpecEvidenceMismatch,
			core.ProblemLevelError, p.specMismatchMessage(check), fixSpecEvidence)
	}
}

func (p *evidencePass) specNotCodeMessage(check *evidence.SpecCheckResult) string {
	path := p.specEvidencePath(check.Index)
	switch check.QuoteReason {
	case evidence.ReasonPathNotInBundle:
		return fmt.Sprintf(msgSpecNotInDiff, check.Item, path)
	case evidence.ReasonAmbiguousPath:
		return fmt.Sprintf(msgSpecAmbiguous, check.Item, path)
	default:
		return fmt.Sprintf(msgSpecNotCode, check.Item, path)
	}
}

func (p *evidencePass) specEvidencePath(index int) string {
	rows := reviewdoc.SpecChecksTyped(p.review)
	if index < len(rows) {
		return rows[index].Evidence.Path
	}
	return ""
}

func (p *evidencePass) specMismatchMessage(check *evidence.SpecCheckResult) string {
	rows := reviewdoc.SpecChecksTyped(p.review)
	if check.Index < len(rows) {
		return fmt.Sprintf(msgSpecMismatch, check.Item, p.specEvidencePath(check.Index), rows[check.Index].Evidence.Line)
	}
	return fmt.Sprintf(msgSpecMismatch, check.Item, "", 0)
}

func (p *evidencePass) coverageMin() int {
	if p.run != nil && p.run.Resolved != nil {
		if captured := p.run.Resolved.Defaults.Values.SpecCoverageMin; captured > 0 {
			return captured
		}
	}
	return evidence.DefaultSpecCoverageMin
}

func specBlocks(dir string) []evidence.SpecBlock {
	raw, err := noblock.ReadFile(dir + contextTextSuffix)
	if err != nil {
		return nil
	}
	roles := contextRoles(dir)
	var blocks []evidence.SpecBlock
	for i, block := range parseContextBlocks(string(raw)) {
		if roles[block.source] != specRole {
			continue
		}
		blocks = append(blocks, evidence.SpecBlock{Index: i, Text: block.body})
	}
	return blocks
}

func specSources(dir string) []string {
	var sources []string
	for _, entry := range readcommon.ContextEntries(dir) {
		if entry.Role == specRole {
			sources = append(sources, entry.Source)
		}
	}
	return sources
}

func contextRoles(dir string) map[string]string {
	entries := readcommon.ContextEntries(dir)
	roles := make(map[string]string, len(entries))
	for _, entry := range entries {
		roles[entry.Source] = entry.Role
	}
	return roles
}

type contextBlock struct {
	source string
	body   string
}

func parseContextBlocks(text string) []contextBlock {
	const (
		openPrefix  = "<<<UNTRUSTED "
		closePrefix = "<<<END UNTRUSTED "
	)
	var blocks []contextBlock
	var current []string
	inBlock := false
	for line := range strings.SplitSeq(text, newline) {
		switch {
		case strings.HasPrefix(line, closePrefix):
			blocks = append(blocks, contextBlockOf(current))
			current, inBlock = nil, false
		case strings.HasPrefix(line, openPrefix):
			current, inBlock = nil, true
		case inBlock:
			current = append(current, line)
		}
	}
	return blocks
}

func contextBlockOf(lines []string) contextBlock {
	if len(lines) == 0 {
		return contextBlock{}
	}
	return contextBlock{source: lines[0], body: strings.Join(lines[1:], newline)}
}

func (p *evidencePass) result() *core.EvidenceReceipt {
	listed, omitted := core.ListProblems(p.problems)
	return &core.EvidenceReceipt{
		Head:         p.head,
		DiffSHA256:   p.sha,
		Quotes:       p.quotes,
		Gaps:         p.gapList(listed),
		GapsOmitted:  omitted,
		Receipts:     p.receiptSummary(),
		Spec:         p.specSummary(),
		Diagram:      p.diagram.Summary(),
		Insufficient: p.insufficient(),
	}
}

func (p *evidencePass) gapList(listed []Problem) []string {
	out := make([]string, 0, len(listed))
	var warnings []string
	for i := range listed {
		if listed[i].Level == core.ProblemLevelError {
			msg := listed[i].Message
			if listed[i].Code == core.ProblemCodeExecutionIncomplete {
				msg = panelcore.ExecutionEvidencePrefix + msg
			}
			out = append(out, msg)
			continue
		}
		warnings = append(warnings, listed[i].Message)
	}
	if p.drift {
		out = append(out, msgEvidenceDrift)
	}
	return append(out, warnings...)
}

func (p *evidencePass) insufficient() bool {
	for i := range p.problems {
		if p.problems[i].BlocksEvidence() {
			return true
		}
	}
	return false
}

func (p *evidencePass) receiptSummary() core.EvidenceReceipts {
	return core.EvidenceReceipts{
		Total:    p.receipts.Total,
		Covered:  p.receipts.Covered,
		Exempt:   p.receipts.Exempt,
		Complete: p.receipts.Complete && !p.unkeyable,
	}
}

func (p *evidencePass) specSummary() core.EvidenceSpec {
	if p.spec == nil {
		return core.EvidenceSpec{Met: true}
	}
	return core.EvidenceSpec{
		Total:   p.spec.Total,
		Covered: p.spec.Covered,
		Min:     p.spec.Threshold,
		Met:     p.spec.CoverageMet,
	}
}

func (p *evidencePass) add(path, code, level, message, fix string) {
	p.problems = append(p.problems, Problem{
		Path:    path,
		Code:    code,
		Level:   level,
		Message: message,
		Fix:     fix,
	})
}
