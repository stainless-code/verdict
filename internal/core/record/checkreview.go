package recordcore

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/brief"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/recipe"
	"github.com/stainless-code/verdict/internal/diagram"
	"github.com/stainless-code/verdict/internal/evidence"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/kb"
)

// CheckResult is CheckReview's output: the problems in document order, at most
// 50 of them with errors ahead of warnings for a place, the overflow past that
// cap, the evidence receipt the bundle bytes support, and the summary a clean
// dry run reports.
type CheckResult struct {
	Evidence  *EvidenceCheck    `json:"evidence,omitempty"`
	Problems  []Problem         `json:"problems"`
	Summary   core.CheckSummary `json:"summary"`
	Truncated int               `json:"problems_truncated"`
	// Errors counts the shape errors and the evidence errors together, so
	// "no errors" means the review is both well shaped and evidenced.
	Errors   int `json:"errors"`
	Warnings int `json:"warnings"`
}

// EvidenceCheck is the check's evidence half, kept behind one pointer so
// CheckResult stays small enough to pass by value: the receipt the bundle
// stores, the pass's gaps as ordinary problems in the pass's order, how many of
// all the gaps are errors, and how many the capped list left out. The gaps are
// separate from Problems so a consumer that refuses on a malformed document
// (record's bad-review-input) keeps reading only the shape check, while the
// repair loop feeds both lists to the agent in one re-prompt.
type EvidenceCheck struct {
	Receipt  *core.EvidenceReceipt `json:"receipt,omitempty"`
	Problems []Problem             `json:"problems"`
	// every holds the problems before the cap, so a later change of level
	// recounts all of them. It stays out of the JSON: see [EvidenceCheck.Demote]
	// for a check that lacks it.
	every     []Problem
	Errors    int `json:"errors"`
	Truncated int `json:"problems_truncated,omitempty"`
}

// evidenceReceipt returns the stored receipt, or nil when the bytes never
// decoded and no evidence pass ran.
func (c CheckResult) evidenceReceipt() *core.EvidenceReceipt {
	if c.Evidence == nil {
		return nil
	}
	return c.Evidence.Receipt
}

// ShapeErrors is the count of the review's own (non-evidence) errors: the
// number record's bad-review-input refusal reports.
func (c CheckResult) ShapeErrors() int {
	if c.Evidence == nil {
		return c.Errors
	}
	return c.Errors - c.Evidence.Errors
}

// CheckInput carries everything the one review checker can validate beyond
// review.json: the fetched diff, the chunk manifest's names, and the optional
// verification claims. Empty fields leave that check out.
type CheckInput struct {
	ExcludedPaths   map[string]bool
	Diff            string
	HeadSHA         string
	ChunkNames      []string
	ChunkManifest   string
	Verification    []byte
	HasVerification bool
}

// Problem is one CheckReview finding.
type Problem = core.Problem

const (
	problemCap           = 50
	nearestKeyMax        = 64
	problemRoot          = "$"
	fieldSchemaVersion   = "schema_version"
	problemSchemaVersion = "$." + fieldSchemaVersion
	problemFindings      = "findings"
	problemSpecChecks    = "spec_checks"
	problemReceipts      = "receipts"
	problemSummary       = "summary"
	problemDiagram       = "diagram"
	msgUnknownField      = "unknown field %q"
	msgNotString         = "value must be a string"
	fixRemoveIt          = "remove it"
	problemRationale     = "rationale"
	problemPathSuffix    = ".path"
	exampleFile          = "file.go"
	exampleLine          = 10
	exampleEllipsis      = "..."
	exampleImportant     = "important"
	exampleWontFix       = "wont-fix"
	exampleFalsePositive = "false-positive"
	maxSummaryRunes      = 2000
	maxSpecNoteRunes     = 500
	specNoteKey          = "note"
	specStatusUnmet      = "unmet"
	specStatusNA         = "n/a"
	prefixMissing        = "missing "
	prefixWrite          = "write "
)

var (
	knownReviewKeys = []string{
		"execution", fieldSchemaVersion, problemFindings, problemSpecChecks, problemReceipts, problemSummary, suppressedKey,
		fieldResolved, fieldTriage, fieldChunks, fieldCoverage, fieldSecuritySummary, fieldRisk,
		problemDiagram,
	}
	knownFindingKeys = []string{
		fieldPath, fieldLine, fieldStartLine, fieldSide, fieldClaim, fieldQuote, fieldConfidenceInput,
		fieldRigor, fieldSeverity, fieldCategory, fieldSources, fieldSuggestion, fieldBrief, fieldKB, fieldLens, "reproduction",
	}
	knownSpecCheckKeys = []string{fieldItem, fieldStatus, specNoteKey, fieldEvidence}
	knownEvidenceKeys  = []string{fieldPath, fieldLine, fieldQuote}
	knownReceiptKeys   = []string{"hunk", fieldQuote}
	knownTriageKeys    = []string{fieldSig, fieldStatus, problemRationale}
	knownCoverageKeys  = []string{fieldFile, fieldRanges}
	knownRiskKeys      = []string{fieldLevel, problemRationale, fieldAssessedHead}
	reviewKeys         = []string{tierCritical, exampleImportant, "informational"}
	finderConfidence   = []string{confidenceHigh, "medium", "low"}
	specStatuses       = []string{"met", "violated", "unmet", "n/a"}
	riskLevels         = []string{"low", "medium", "high", "critical"}
	rigorKeys          = []string{rungSaid, rungPointed, rungWalked, rungRan, rungReproduced}
	triageStatuses     = []string{"open", exampleWontFix, exampleFalsePositive, "deferred"}
)

// CheckReview validates a review.json against a unified diff. It is pure: it
// reads no store and writes nothing, and it collects every problem instead of
// stopping at the first.
func CheckReview(review []byte, diff string) CheckResult {
	return CheckReviewInput(review, CheckInput{Diff: diff})
}

// CheckReviewInput runs the same checker with the bundle inputs it can also
// validate: chunk attestation names and verification claims. It reads nothing.
//
//nolint:gocritic // the small input struct is copied once per call
func CheckReviewInput(review []byte, in CheckInput) CheckResult {
	c := &checker{
		res:             CheckResult{Problems: []Problem{}},
		hunks:           hunks.Parse(in.Diff),
		diff:            in.Diff,
		excludedPaths:   in.ExcludedPaths,
		headSHA:         in.HeadSHA,
		chunkNames:      in.ChunkNames,
		chunkManifest:   in.ChunkManifest,
		hasChunks:       in.ChunkNames != nil,
		verification:    in.Verification,
		hasVerification: in.HasVerification,
	}
	if problem := invalidJSON(review); problem != nil {
		c.add(*problem)
		return *c.result()
	}
	doc, err := jq.DecodeOrdered(review)
	if err != nil {
		c.invalidJSON(err)
		return *c.result()
	}
	obj, ok := doc.(*jq.Obj)
	if !ok {
		c.add(c.problem(problemRoot, core.ProblemCodeWrongType, core.ProblemLevelError,
			"review.json must hold a JSON object",
			"write one JSON object with schema_version and findings[]", reviewObjectExample()))
		return *c.result()
	}
	c.checkReview(obj)
	c.checkVerification()
	return *c.result()
}

type checker struct {
	excludedPaths   map[string]bool
	diffIndex       *evidence.DiffIndex
	hunks           []hunks.Hunk
	chunkNames      []string
	diff            string
	chunkManifest   string
	headSHA         string
	verification    []byte
	res             CheckResult
	comments        int
	moved           int
	hasChunks       bool
	hasVerification bool
}

func (c *checker) result() *CheckResult {
	c.capProblems()
	c.res.Summary = core.CheckSummary{
		Findings:           c.comments,
		AnchorsMovedToBody: c.moved,
	}
	if c.res.Problems == nil {
		c.res.Problems = []Problem{}
	}
	return &c.res
}

//nolint:gocritic // Problem is copied once into the result
func (c *checker) add(p Problem) {
	switch p.Level {
	case core.ProblemLevelError:
		c.res.Errors++
	case core.ProblemLevelWarning:
		c.res.Warnings++
	}
	c.res.Problems = append(c.res.Problems, p)
	// Capping in batches keeps memory bounded on a document that is mostly
	// problems, and picks the same list one pass at the end would.
	if len(c.res.Problems) >= 2*problemCap {
		c.capProblems()
	}
}

// capProblems cuts the list to the cap and counts what it drops.
func (c *checker) capProblems() {
	listed, omitted := listProblems(c.res.Problems)
	c.res.Problems = listed
	c.res.Truncated += omitted
}

func (c *checker) problem(path, code, level, message, fix string, example ...any) Problem {
	p := Problem{Path: path, Code: code, Level: level, Message: message, Fix: fix}
	if len(example) > 0 {
		p.Example = example[0]
	}
	return p
}

func (c *checker) wrongType(path, message, fix string, example ...any) {
	c.add(c.problem(path, core.ProblemCodeWrongType, core.ProblemLevelError, message, fix, example...))
}

func (c *checker) missing(path, message, fix string, example ...any) {
	c.add(c.problem(path, core.ProblemCodeMissingField, core.ProblemLevelError, message, fix, example...))
}

func (c *checker) badEnum(path, message, fix string, example any) {
	c.add(c.problem(path, core.ProblemCodeBadEnum, core.ProblemLevelError, message, fix, example))
}

func (c *checker) outOfRange(path, message, fix string, example any) {
	c.add(c.problem(path, core.ProblemCodeOutOfRange, core.ProblemLevelError, message, fix, example))
}

// unknownRoot refuses a root key review.schema.json does not publish. The
// document is closed, so an old-shape key such as approved, body or comments
// has no reader and must be rewritten, not ignored.
func (c *checker) unknownRoot(key string) {
	fix := "remove it"
	if near := nearest(key, knownReviewKeys); near != "" {
		fix = fmt.Sprintf("remove it or rename it to the nearest known key %q", near)
	}
	c.add(c.problem(problemRoot+"."+key, core.ProblemCodeUnknownField, core.ProblemLevelError,
		fmt.Sprintf(msgUnknownField, key), fix))
}

func (c *checker) unknown(path, key string, known []string) {
	fix := "remove it"
	if near := nearest(key, known); near != "" {
		fix = fmt.Sprintf("remove it or rename it to the nearest known key %q", near)
	}
	c.add(c.problem(path+"."+key, core.ProblemCodeUnknownField, core.ProblemLevelWarning,
		fmt.Sprintf(msgUnknownField, key), fix))
}

// checkReview walks the top-level object in document order.
//
//nolint:cyclop,revive // one branch per published review key
func (c *checker) checkReview(obj *jq.Obj) {
	for _, key := range obj.Keys {
		v, _ := obj.Get(key)
		switch key {
		case "execution":
			c.checkExecutionReference(v)
		case fieldSchemaVersion:
			c.checkSchemaVersion(v, reviewVersion(obj))
		case problemFindings:
			c.checkFindings(v)
		case problemSpecChecks:
			c.checkSpecChecks(v)
		case problemReceipts:
			c.checkReceipts(v)
		case problemSummary:
			c.checkSummary(v)
		case problemDiagram:
			c.checkDiagram(v)
		case suppressedKey:
		case fieldResolved:
			c.checkStringArray("$.resolved", v, "list finding sigs as strings")
		case fieldTriage:
			c.checkTriage(v)
		case fieldSecuritySummary:
			c.checkSecuritySummary(v)
		case fieldRisk:
			c.checkRisk(v)
		case fieldChunks:
			c.checkChunks(v)
		case fieldCoverage:
			c.checkCoverage(v)
		default:
			c.unknownRoot(key)
		}
	}
	if _, ok := obj.Get(fieldSchemaVersion); !ok {
		version := reviewVersion(obj)
		c.missing(problemSchemaVersion, "missing schema_version", fmt.Sprintf("set \"schema_version\": %q", version), version)
	}
	if _, ok := obj.Get(problemFindings); !ok {
		c.missing("$.findings", "missing findings", "write \"findings\": []", []any{})
	}
	if findings, ok := obj.Get(problemFindings); ok {
		if items, ok := findings.([]any); ok && len(items) == 0 {
			summary, _ := obj.Get(problemSummary)
			if jq.StrOf(summary) == "" {
				c.add(c.problem(problemRoot+"."+problemSummary, core.ProblemCodeEmptyFindingsNeedsSummary,
					core.ProblemLevelError, "a review with no findings needs a non-empty summary",
					"set summary to a short explanation of the clean review",
					"Reviewed the diff; no defects found."))
			}
		}
	}
	if c.hasChunks {
		if _, ok := obj.Get(fieldChunks); !ok {
			c.unattestedChunks()
		}
	}
}

func (c *checker) checkSchemaVersion(v any, version string) {
	s, ok := v.(string)
	if !ok {
		c.wrongType(problemSchemaVersion, fmt.Sprintf("schema_version must be the string %q", version),
			fmt.Sprintf("set \"schema_version\": %q", version), version)
		return
	}
	if s != version {
		c.badEnum(problemSchemaVersion, fmt.Sprintf("unknown schema_version %q", s),
			"write the only supported version", version)
	}
}

// reviewVersion is the version the document's own execution reference selects:
// an aggregate review carrying one is version 2, and everything else is
// version 1. Every schema_version diagnostic hands it back, so a repair hint
// never names a version the same document would fail on again.
func reviewVersion(obj *jq.Obj) string {
	if execution, ok := obj.Get("execution"); ok && execution != nil {
		return schemaVersion2
	}
	return schemaVersion1
}

func (c *checker) checkString(path string, v any, required bool, fix string) {
	if v == nil && !required {
		return
	}
	if _, ok := v.(string); !ok {
		if required && v == nil {
			c.missing(path, "missing required string", fix, "...")
			return
		}
		c.wrongType(path, msgNotString, fix, exampleEllipsis)
	}
}

// checkFilled checks a string review.schema.json closes with minLength 1: an
// empty value is as useless as an absent one, so it refuses the same way.
func (c *checker) checkFilled(path string, v any, fix string) {
	str, isString := v.(string)
	if isString && str != "" {
		return
	}
	if v == nil {
		c.missing(path, "missing required string", fix, exampleEllipsis)
		return
	}
	if !isString {
		c.wrongType(path, msgNotString, fix, exampleEllipsis)
		return
	}
	c.outOfRange(path, "value must not be empty", fix, exampleEllipsis)
}

func (c *checker) checkStringArray(path string, v any, fix string) {
	if v == nil || v == false {
		return
	}
	items, ok := v.([]any)
	if !ok {
		c.wrongType(path, "value must be an array of strings", fix, []string{exampleEllipsis})
		return
	}
	for i, item := range items {
		if _, ok := item.(string); !ok {
			c.wrongType(fmt.Sprintf("%s[%d]", path, i), "array entry must be a string", fix, exampleEllipsis)
		}
	}
}

func (c *checker) checkFindings(v any) {
	items, ok := v.([]any)
	if !ok {
		c.wrongType("$.findings", "findings must be an array",
			"write an array of {path, line, severity, claim, quote, confidence} objects", []any{findingExample()})
		return
	}
	c.comments = len(items)
	for i, item := range items {
		c.checkFinding(i, item)
	}
}

func (c *checker) checkSpecChecks(v any) {
	items, ok := v.([]any)
	if !ok {
		c.wrongType("$.spec_checks", "spec_checks must be an array", "write an array of spec check objects", []any{})
		return
	}
	for i, item := range items {
		base := fmt.Sprintf("$.spec_checks[%d]", i)
		m, ok := item.(*jq.Obj)
		if !ok {
			c.wrongType(base, "spec check must be an object", "write {item, status, evidence}",
				specCheckExample())
			continue
		}
		c.checkSpecCheckFields(base, m)
		c.requireKeys(base, m, requiredSpecCheckKeys(m))
		c.checkSpecNoteRules(i, m)
	}
}

// requiredSpecCheckKeys names the keys one row must publish. `evidence` is
// required where a diff line exists to quote and refused everywhere else: a
// requirement nothing implements, and one that does not apply, have no line an
// agent could honestly cite.
func requiredSpecCheckKeys(m *jq.Obj) []string {
	keys := []string{fieldItem, fieldStatus}
	if specNeedsEvidence(m) {
		keys = append(keys, fieldEvidence)
	}
	return keys
}

// specNeedsEvidence reports whether the row's status is one the code answers:
// `met` and `violated` cite a diff line, and every other status may not.
func specNeedsEvidence(m *jq.Obj) bool {
	name := specStatusName(m)
	return name != specStatusUnmet && name != specStatusNA
}

// specStatusName reads the row's status as text. An absent or non-string value
// reads empty, which needs evidence and fails the enum check on its own, so the
// two readers never depend on which problem reports the bad value.
func specStatusName(m *jq.Obj) string {
	status, _ := m.Get(fieldStatus)
	return jq.StrOf(status)
}

// checkSpecCheckFields dispatches every published spec-check key.
func (c *checker) checkSpecCheckFields(base string, m *jq.Obj) {
	needsEvidence := specNeedsEvidence(m)
	for _, key := range m.Keys {
		value, _ := m.Get(key)
		switch key {
		case fieldItem:
			c.checkFilled(base+pathDot+fieldItem, value, "quote the spec item")
		case "finding_sig":
			c.checkString(base+".finding_sig", value, false, "use the full union finding signature")
		case fieldStatus:
			c.checkEnum(base+pathDot+fieldStatus, value, specStatuses, "use met, violated, unmet or n/a")
		case specNoteKey:
			c.checkSpecNote(base+pathDot+specNoteKey, value)
		case fieldEvidence:
			if needsEvidence {
				c.checkEvidence(base+pathDot+fieldEvidence, value)
			}
		default:
			c.unknown(base, key, knownSpecCheckKeys)
		}
	}
}

// checkSpecNote validates the optional one-line reason a spec row carries.
// An empty note is as useless as an absent one, so both fail the same way.
func (c *checker) checkSpecNote(base string, v any) {
	note, ok := v.(string)
	if !ok {
		c.wrongType(base, "note must be a string", "write one line saying why", exampleEllipsis)
		return
	}
	if utf8.RuneCountInString(note) > maxSpecNoteRunes {
		c.outOfRange(base, fmt.Sprintf("note must be at most %d characters (got %d)",
			maxSpecNoteRunes, utf8.RuneCountInString(note)),
			"shorten the note to one line", exampleEllipsis)
		return
	}
	if strings.TrimSpace(note) == "" {
		c.outOfRange(base, "note must not be empty", "write one line saying why", exampleEllipsis)
	}
}

// checkSpecNoteRules enforces the note each status owes. `unmet` declares a
// requirement the change does not deliver, so it must say what is missing —
// an unjustified unmet row is an error. `n/a` claims the requirement does not
// apply, which rows already in the wild leave unexplained: that stays a
// warning, and --strict or strict_input promotes it.
func (c *checker) checkSpecNoteRules(index int, m *jq.Obj) {
	switch specStatusName(m) {
	case specStatusUnmet:
		if !hasSpecNote(m) {
			c.add(core.SpecNoteMissingProblem(index))
		}
	case specStatusNA:
		if !hasSpecNote(m) {
			c.add(core.SpecNAUnjustifiedProblem(index))
		}
	}
}

// hasSpecNote reports whether a spec row carries a non-blank note.
func hasSpecNote(m *jq.Obj) bool {
	nv, ok := m.Get(specNoteKey)
	if !ok {
		return false
	}
	note, ok := nv.(string)
	return ok && strings.TrimSpace(note) != ""
}

func (c *checker) checkEvidence(base string, v any) {
	m, ok := v.(*jq.Obj)
	if !ok {
		c.wrongType(base, "evidence must be an object", "write {path, line, quote}", evidenceExample())
		return
	}
	for _, key := range m.Keys {
		value, _ := m.Get(key)
		switch key {
		case fieldPath:
			c.checkString(base+".path", value, true, "name the code path")
		case fieldLine:
			if _, ok := jq.IntOf(value); !ok {
				c.wrongType(base+".line", "line must be an integer", "use the code line number", exampleLine)
			}
		case fieldQuote:
			c.checkFilled(base+pathDot+fieldQuote, value, "quote the code line")
		default:
			c.unknown(base, key, knownEvidenceKeys)
		}
	}
	c.requireKeys(base, m, knownEvidenceKeys)
}

func (c *checker) checkReceipts(v any) {
	items, ok := v.([]any)
	if !ok {
		c.wrongType("$.receipts", "receipts must be an array", "write an array of {hunk, quote} objects", []any{})
		return
	}
	for i, item := range items {
		base := fmt.Sprintf("$.receipts[%d]", i)
		m, ok := item.(*jq.Obj)
		if !ok {
			c.wrongType(base, "receipt must be an object", "write {hunk, quote}",
				map[string]any{"hunk": "@@ -1 +1 @@", fieldQuote: exampleEllipsis})
			continue
		}
		c.checkReceiptFields(base, m)
		c.requireKeys(base, m, knownReceiptKeys)
	}
}

// checkReceiptFields dispatches every published receipt key.
func (c *checker) checkReceiptFields(base string, m *jq.Obj) {
	for _, key := range m.Keys {
		value, _ := m.Get(key)
		switch key {
		case fieldHunk, fieldQuote:
			c.checkFilled(base+pathDot+key, value, prefixWrite+key)
		default:
			c.unknown(base, key, knownReceiptKeys)
		}
	}
}

// requireKeys reports every published key the object omits.
func (c *checker) requireKeys(base string, m *jq.Obj, keys []string) {
	for _, key := range keys {
		if _, has := m.Get(key); !has {
			c.missing(base+pathDot+key, prefixMissing+key, prefixWrite+key, exampleEllipsis)
		}
	}
}

// checkDiagram validates the optional behavioral diagram: a type from the
// supported vocabulary, a bounded title, and nodes and edges that each carry
// the diff line they stand for. Every problem here is one warning, because the
// block is decoration: a malformed element drops, an out-of-scope type omits
// the block, and nothing here is a reason to refuse the review.
func (c *checker) checkDiagram(v any) {
	if v == nil {
		return // the published schema admits null: no diagram
	}
	m, ok := v.(*jq.Obj)
	if !ok {
		c.diagramProblem("$.diagram", "diagram must be an object", "write {type, nodes, edges}")
		return
	}
	for _, key := range m.Keys {
		value, _ := m.Get(key)
		c.checkDiagramKey(key, value)
	}
	for _, key := range []string{fieldType, fieldNodes} {
		if _, has := m.Get(key); !has {
			c.diagramProblem("$.diagram"+pathDot+key, prefixMissing+key, prefixWrite+key+` (the diagram is optional)`)
		}
	}
	c.checkDiagramEdgeRefs(m, c.diagramNodeIDs(m))
}

// diagramNodeIDs collects the node ids edges may name, warning on every id an
// earlier node already took: the renderer keeps the first node with an id and
// drops the rest, so the author hears about the drop here.
func (c *checker) diagramNodeIDs(m *jq.Obj) map[string]bool {
	first := map[string]int{}
	for i, item := range objArray(m, fieldNodes) {
		id := objString(asObj(item), fieldID)
		if id == "" {
			continue
		}
		if at, seen := first[id]; seen {
			c.diagramProblem(fmt.Sprintf("$.diagram.nodes[%d].id", i),
				fmt.Sprintf("node id %q repeats nodes[%d]; this node is dropped", id, at), "give every node its own id")
			continue
		}
		first[id] = i
	}
	ids := make(map[string]bool, len(first))
	for id := range first {
		ids[id] = true
	}
	return ids
}

// checkDiagramEdgeRefs warns on every edge end that names no node: the
// renderer drops such an edge, so the author hears about the drop here.
func (c *checker) checkDiagramEdgeRefs(m *jq.Obj, ids map[string]bool) {
	for i, item := range objArray(m, fieldEdges) {
		el := asObj(item)
		for _, key := range []string{fieldFrom, fieldTo} {
			if name := objString(el, key); name != "" && !ids[name] {
				c.diagramProblem(fmt.Sprintf("$.diagram.edges[%d].%s", i, key),
					fmt.Sprintf("edge %s %q names no node; this edge is dropped", key, name),
					"use the id of a node in diagram.nodes")
			}
		}
	}
}

// checkDiagramKey checks one root key of the diagram object.
func (c *checker) checkDiagramKey(key string, value any) {
	switch key {
	case fieldType:
		c.checkDiagramType("$.diagram.type", value)
	case fieldTitle:
		c.checkDiagramTitle("$.diagram.title", value)
	case fieldNodes:
		c.checkDiagramNodes(value)
	case fieldEdges:
		c.checkDiagramEdges(value)
	default:
		c.diagramProblem("$.diagram"+pathDot+key, fmt.Sprintf(msgUnknownField, key), fixRemoveIt)
	}
}

// diagramProblem records one diagram defect as a warning with the one code the
// vocabulary gives it, so no diagram fault can withhold approval.
func (c *checker) diagramProblem(path, message, fix string) {
	c.add(c.problem(path, core.ProblemCodeDiagramInvalid, core.ProblemLevelWarning, message, fix))
}

// checkDiagramType checks the one required closed-set value.
func (c *checker) checkDiagramType(path string, v any) {
	name, ok := v.(string)
	if !ok {
		c.diagramProblem(path, "diagram.type must be a string", "use "+strings.Join(diagram.Types(), ", "))
		return
	}
	if !slices.Contains(diagram.Types(), name) {
		c.diagramProblem(path, fmt.Sprintf("diagram.type %q is out of scope", name),
			"use "+strings.Join(diagram.Types(), ", ")+"; any other type is omitted")
	}
}

// checkDiagramTitle checks the optional title's length only: an empty title is
// the same as no title.
func (c *checker) checkDiagramTitle(path string, v any) {
	s, ok := v.(string)
	if !ok {
		c.diagramProblem(path, "diagram.title must be a string", "use a short title")
		return
	}
	if runes := utf8.RuneCountInString(s); runes > diagram.Caps.TitleRunes {
		c.diagramProblem(path, fmt.Sprintf("diagram.title must be at most %d characters (got %d)", diagram.Caps.TitleRunes, runes),
			"shorten the title")
	}
}

// checkDiagramNodes checks the node array: at least one node, at most the cap
// the renderer draws, and every node's own closed shape.
func (c *checker) checkDiagramNodes(v any) {
	items, ok := v.([]any)
	if !ok {
		c.diagramProblem("$.diagram.nodes", "diagram.nodes must be an array", "write [{id, label, evidence}]")
		return
	}
	if len(items) == 0 {
		c.diagramProblem("$.diagram.nodes", "diagram.nodes must not be empty", "list at least one node")
	}
	c.checkDiagramCap("$.diagram.nodes", len(items), diagram.Caps.Nodes, "nodes")
	for i, item := range items {
		base := fmt.Sprintf("$.diagram.nodes[%d]", i)
		m, ok := item.(*jq.Obj)
		if !ok {
			c.diagramProblem(base, "node must be an object", "write {id, label, evidence}")
			continue
		}
		c.checkDiagramElement(base, m, []string{fieldID, fieldLabel, fieldEvidence}, []string{fieldID})
	}
}

// checkDiagramEdges checks the optional edge array, its cap, and every edge's
// own closed shape.
func (c *checker) checkDiagramEdges(v any) {
	items, ok := v.([]any)
	if !ok {
		c.diagramProblem("$.diagram.edges", "diagram.edges must be an array", "write [{from, to, label, evidence}]")
		return
	}
	c.checkDiagramCap("$.diagram.edges", len(items), diagram.Caps.Edges, "edges")
	for i, item := range items {
		base := fmt.Sprintf("$.diagram.edges[%d]", i)
		m, ok := item.(*jq.Obj)
		if !ok {
			c.diagramProblem(base, "edge must be an object", "write {from, to, label, evidence}")
			continue
		}
		c.checkDiagramElement(base, m, []string{fieldFrom, fieldTo, fieldEvidence}, []string{fieldFrom, fieldTo})
	}
}

// checkDiagramCap warns once when a list carries more elements than the block
// draws: the tail is truncated, never drawn past the ceiling.
func (c *checker) checkDiagramCap(path string, got, limit int, what string) {
	if got <= limit {
		return
	}
	c.diagramProblem(path, fmt.Sprintf("diagram carries %d %s (at most %d render)", got, what, limit),
		fmt.Sprintf("keep at most %d %s", limit, what))
}

// checkDiagramElement checks one node or edge: its identifier fields, its
// label, and its quote. required names the keys the element must publish and
// ids the identifier fields capped at [diagram.Caps.IDRunes].
func (c *checker) checkDiagramElement(base string, m *jq.Obj, required, ids []string) {
	for _, key := range m.Keys {
		value, _ := m.Get(key)
		switch {
		case slices.Contains(ids, key):
			c.checkDiagramText(base+pathDot+key, value, diagram.Caps.IDRunes)
		case key == fieldLabel:
			c.checkDiagramText(base+pathDot+key, value, diagram.Caps.LabelRunes)
		case key == fieldEvidence:
			c.checkDiagramAnchor(base+pathDot+key, value)
		default:
			c.diagramProblem(base+pathDot+key, fmt.Sprintf(msgUnknownField, key), fixRemoveIt)
		}
	}
	for _, key := range required {
		if _, has := m.Get(key); !has {
			c.diagramProblem(base+pathDot+key, prefixMissing+key, prefixWrite+key)
		}
	}
}

// checkDiagramText checks one required string field: non-empty and inside its
// rune ceiling.
func (c *checker) checkDiagramText(path string, v any, maxRunes int) {
	s, ok := v.(string)
	if !ok {
		c.diagramProblem(path, msgNotString, "use a short line of text")
		return
	}
	if strings.TrimSpace(s) == "" {
		c.diagramProblem(path, "value must not be empty", "name what the element stands for")
		return
	}
	if runes := utf8.RuneCountInString(s); runes > maxRunes {
		c.diagramProblem(path, fmt.Sprintf("value must be at most %d characters (got %d)", maxRunes, runes),
			fmt.Sprintf("shorten it to %d characters", maxRunes))
	}
}

// checkDiagramAnchor checks the quoted diff line one element stands for. It is
// the spec_checks evidence shape — `path`, `line`, `quote`, nothing else — so
// the same A2 reading a spec check gets applies unchanged.
func (c *checker) checkDiagramAnchor(path string, v any) {
	m, ok := v.(*jq.Obj)
	if !ok {
		c.diagramProblem(path, "evidence must be an object", "write {path, line, quote}")
		return
	}
	for _, key := range m.Keys {
		value, _ := m.Get(key)
		c.checkDiagramAnchorKey(path+pathDot+key, key, value)
	}
	for _, key := range knownEvidenceKeys {
		if _, has := m.Get(key); !has {
			c.diagramProblem(path+pathDot+key, prefixMissing+key, prefixWrite+key)
		}
	}
}

// checkDiagramAnchorKey checks one key of a diagram element's evidence.
func (c *checker) checkDiagramAnchorKey(path, key string, value any) {
	switch key {
	case fieldPath:
		c.checkFilledDiagram(path, value, "name the changed path")
	case fieldQuote:
		c.checkFilledDiagram(path, value, "quote the code line")
	case fieldLine:
		if _, ok := jq.IntOf(value); !ok {
			c.diagramProblem(path, "line must be an integer", "use the code line number")
		}
	default:
		c.diagramProblem(path, fmt.Sprintf(msgUnknownField, key), "remove it; evidence is {path, line, quote}")
	}
}

// checkFilledDiagram checks a required string the quote matcher needs
// non-empty; fix names what the field should carry.
func (c *checker) checkFilledDiagram(path string, v any, fix string) {
	s, ok := v.(string)
	if !ok {
		c.diagramProblem(path, msgNotString, fix)
		return
	}
	if strings.TrimSpace(s) == "" {
		c.diagramProblem(path, "value must not be empty", fix)
	}
}

func (c *checker) checkSummary(v any) {
	s, ok := v.(string)
	if !ok {
		c.wrongType("$.summary", "summary must be a string", "write a short summary", exampleEllipsis)
		return
	}
	if runes := utf8.RuneCountInString(s); runes > maxSummaryRunes {
		c.outOfRange("$.summary", fmt.Sprintf("summary must be at most %d characters (got %d)", maxSummaryRunes, runes),
			"shorten the summary", exampleEllipsis)
	}
}

func (c *checker) checkFinding(i int, item any) {
	base := fmt.Sprintf("$.findings[%d]", i)
	m, ok := item.(*jq.Obj)
	if !ok {
		c.wrongType(base, "finding must be an object",
			"write one {path, line, severity, claim, quote, confidence} object", findingExample())
		return
	}
	pathValue, hasPath := m.Get(fieldPath)
	path, pathOK := pathValue.(string)
	if !pathOK {
		if hasPath {
			c.wrongType(base+problemPathSuffix, "path must be a string", "use a changed file path", exampleFile)
		} else {
			c.missing(base+problemPathSuffix, "missing path", "add the changed file path", exampleFile)
		}
	}
	c.checkFindingFields(base, m)
	c.requireKeys(base, m, []string{fieldLine, fieldSeverity, fieldClaim, fieldQuote, fieldConfidenceInput})
	moved := c.moved
	c.checkAnchor(base, m, path, pathOK)
	if hasSuggestionFence(m) && c.moved == moved {
		c.moved++
	}
}

// checkFindingFields dispatches every published finding key. The path is
// checked by the caller so its wrong-type and missing cases stay distinct.
func (c *checker) checkFindingFields(base string, m *jq.Obj) {
	for _, key := range m.Keys {
		v, _ := m.Get(key)
		if !c.checkFindingText(base, key, v) && !c.checkFindingShape(base, key, v) {
			c.unknown(base, key, knownFindingKeys)
		}
	}
	if _, hasRigor := m.Get(fieldRigor); !hasRigor {
		c.checkRigor(base, nil)
	}
}

// checkFindingText checks the keys whose value is one scalar in place, and
// reports whether it knew the key.
func (c *checker) checkFindingText(base, key string, v any) bool {
	switch key {
	case fieldPath:
	case fieldLine, fieldStartLine:
		if _, ok := jq.IntOf(v); !ok {
			c.wrongType(base+pathDot+key, key+" must be an integer", "use the code line number", exampleLine)
		}
	case fieldSide:
		c.checkSide(base+pathDot+fieldSide, v)
	case fieldClaim:
		c.checkFilled(base+pathDot+fieldClaim, v, "state the defect")
	case fieldQuote:
		c.checkFilled(base+pathDot+fieldQuote, v, "quote the code at path:line")
	case fieldConfidenceInput:
		c.checkEnum(base+pathDot+fieldConfidenceInput, v, finderConfidence, "use high, medium or low")
	case fieldLens:
		c.checkLens(base+pathDot+fieldLens, v)
	case fieldSeverity:
		c.checkSeverity(base+pathDot+fieldSeverity, v)
	case fieldCategory:
		c.checkCategory(base+pathDot+fieldCategory, v)
	default:
		return false
	}
	return true
}

// checkFindingShape checks the keys that carry a nested shape, and reports
// whether it knew the key.
func (c *checker) checkFindingShape(base, key string, v any) bool {
	switch key {
	case "reproduction":
		// The bundle-bound capture validates the path and command together.
	case fieldSuggestion:
		c.checkSuggestion(base+pathDot+fieldSuggestion, v)
	case fieldBrief:
		c.checkBrief(base, v)
	case fieldRigor:
		c.checkRigor(base, v)
	case fieldSources:
		c.checkSources(base, v)
	case fieldKB:
		c.checkKB(base+pathDot+fieldKB, v)
	default:
		return false
	}
	return true
}

func (c *checker) checkEnum(path string, v any, values []string, fix string) {
	s, ok := v.(string)
	if !ok {
		c.wrongType(path, msgNotString, fix, values[0])
		return
	}
	if !slices.Contains(values, s) {
		c.badEnum(path, fmt.Sprintf("unknown value %q", s), fix, values[0])
	}
}

func (c *checker) checkSide(path string, v any) {
	if v == nil {
		return
	}
	side, ok := v.(string)
	if !ok {
		c.wrongType(path, "side must be a string", "use RIGHT or LEFT", sideRight)
		return
	}
	if side != sideRight && side != sideLeft {
		c.badEnum(path, fmt.Sprintf("unknown side %q", side), "use RIGHT or LEFT", sideRight)
	}
}

func (c *checker) checkSuggestion(path string, v any) {
	if v == nil {
		return
	}
	s, ok := v.(string)
	if !ok {
		c.wrongType(path, "suggestion must be a string or null", "use a string code suggestion or null", exampleEllipsis)
		return
	}
	if strings.Contains(s, "```") {
		c.add(c.problem(path, core.ProblemCodeWrongType, core.ProblemLevelWarning,
			"suggestion contains a fence — demoting it to body",
			"use an unfenced code suggestion"))
	}
}

// checkLens validates one finding's optional lens provenance: a non-empty
// lowercase slug the recipe grammar accepts. The key is optional — an
// absent lens is fine — but a spelled one must name a lens a recipe can
// select by, so a non-string, empty, or malformed value refuses.
func (c *checker) checkLens(path string, v any) {
	if v == nil {
		return
	}
	s, ok := v.(string)
	if !ok {
		c.wrongType(path, "lens must be a string", "use a lowercase lens id such as \"correctness\"", exampleEllipsis)
		return
	}
	if s == "" {
		c.outOfRange(path, "lens must not be empty", "use a lowercase lens id such as \"correctness\"", exampleEllipsis)
		return
	}
	if !recipe.ValidLensID(s) {
		c.badEnum(path, fmt.Sprintf("lens %q is not a lowercase slug", s),
			"use ^[a-z0-9][a-z0-9-]{0,63}$", exampleEllipsis)
	}
}

func (c *checker) checkKB(path string, v any) {
	if v == nil {
		return
	}
	items, ok := v.([]any)
	if !ok {
		c.wrongType(path, "kb must be an array of rule ids", "use an array of lowercase rule ids")
		return
	}
	for i, item := range items {
		s, ok := item.(string)
		if !ok {
			c.wrongType(fmt.Sprintf("%s[%d]", path, i), "kb id must be a string", "use a lowercase rule id")
			continue
		}
		if !kb.ValidID(s) {
			c.add(c.problem(fmt.Sprintf("%s[%d]", path, i), core.ProblemCodeBadEnum, core.ProblemLevelWarning,
				fmt.Sprintf("kb id %q is malformed", s),
				"use ^[a-z0-9][a-z0-9-]{0,64}$ from .verdict/kb.jsonl"))
		}
	}
}

//nolint:cyclop,gocognit,revive // chunk type, name, and coverage gates read as one block
func (c *checker) checkChunks(v any) {
	if v == nil || v == false {
		if c.hasChunks {
			c.unattestedChunks()
		}
		return
	}
	items, ok := v.([]any)
	if !ok {
		c.wrongType("$.chunks", "chunks must be an array of manifest chunk names",
			"list every manifest chunk name as a string")
		return
	}
	for i, item := range items {
		name, ok := item.(string)
		if !ok {
			c.wrongType(fmt.Sprintf("$.chunks[%d]", i), "chunk name must be a string", "use a manifest chunk name")
			continue
		}
		if c.hasChunks && !slices.Contains(c.chunkNames, name) {
			c.add(c.problem(fmt.Sprintf("$.chunks[%d]", i), core.ProblemCodeBadEnum, core.ProblemLevelWarning,
				fmt.Sprintf("unknown chunk %q in the chunks attestation", name),
				"use a chunk name from "+c.chunkManifest))
		}
	}
	if !c.hasChunks {
		return
	}
	claimed := map[string]bool{}
	for _, item := range items {
		if name, ok := item.(string); ok {
			claimed[name] = true
		}
	}
	var missing []string
	for _, name := range c.chunkNames {
		if !claimed[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		c.add(c.problem("$.chunks", core.ProblemCodeMissingField, core.ProblemLevelError,
			fmt.Sprintf("chunks attestation covers %d of %d manifest chunk(s); missing %s",
				len(c.chunkNames)-len(missing), len(c.chunkNames), strings.Join(missing, ", ")),
			"list every manifest chunk name in top-level chunks", c.chunkNames))
	}
}

func (c *checker) unattestedChunks() {
	c.add(c.problem("$.chunks", core.ProblemCodeMissingField, core.ProblemLevelWarning,
		fmt.Sprintf("chunked bundle %s lists %d chunk(s) but the review carries no chunks attestation",
			c.chunkManifest, len(c.chunkNames)),
		"stamp every manifest chunk name in top-level \"chunks\""))
}

func (c *checker) checkVerification() {
	if !c.hasVerification {
		return
	}
	doc, err := jq.DecodeOrdered(c.verification)
	if err != nil {
		return
	}
	items, ok := doc.([]any)
	if !ok {
		c.wrongType("verification.json", msgMalformedVerifyClaims,
			"write an array of {sig, verdict, verifyCmd}")
		return
	}
	for i, item := range items {
		if _, ok := item.(*jq.Obj); !ok {
			c.wrongType(fmt.Sprintf("verification.json[%d]", i), msgNonObjectVerifyClaim,
				"use {sig, verdict, verifyCmd}")
		}
	}
}

func (c *checker) checkAnchor(base string, m *jq.Obj, path string, pathOK bool) {
	if !pathOK {
		return
	}
	key := stripDiffPrefix(path)
	if c.excludedPaths[key] {
		return
	}
	if !hunks.Indexed(c.hunks, key) {
		c.add(c.problem(base+problemPathSuffix, core.ProblemCodePathNotInDiff, core.ProblemLevelError,
			fmt.Sprintf("path %q is not in the fetched diff", path),
			"anchor the finding on a changed file or move it into the body"))
		return
	}
	lo, hi, side := anchorRange(m)
	want := "NEW"
	if side == sideLeft {
		want = "OLD"
	}
	if hunks.Contains(c.hunks, path, want, lo, hi) || hunks.Contains(c.hunks, stripDiffPrefix(path), want, lo, hi) {
		return
	}
	if c.anchorTranslates(m, want) {
		return
	}
	c.moved++
	c.add(c.problem(base+".line", core.ProblemCodeAnchorOutsideHunk, core.ProblemLevelWarning,
		fmt.Sprintf("anchor %d-%d (%s) is outside every reviewed hunk; record moves it to the body", lo, hi, side),
		"set line/start_line inside a reviewed hunk and keep the finding inline"))
}

// The shape check runs before the merge can move a verified citation onto
// its source line. A recovered anchor should pass here even in strict mode.
func (c *checker) anchorTranslates(m *jq.Obj, side string) bool {
	if unknownSide(m) {
		return false
	}
	if c.diffIndex == nil {
		c.diffIndex = evidence.IndexDiff([]byte(c.diff))
	}
	req := findingQuoteRequest(m)
	res := evidence.MatchQuote(c.diffIndex, req)
	if !res.Translated {
		return false
	}
	lo, hi := translatedAnchor(req, res)
	return hunks.Contains(c.hunks, req.Path, side, lo, hi)
}

func (c *checker) checkRigor(base string, v any) {
	if v == nil || v == false {
		c.add(c.problem(base+".rigor", core.ProblemCodeRigorUnset, core.ProblemLevelWarning,
			"rigor is unset", "set rigor to said|pointed|walked|ran|reproduced", rungWalked))
		return
	}
	s, ok := v.(string)
	if !ok {
		c.wrongType(base+".rigor", "rigor must be a string", "use said|pointed|walked|ran|reproduced", rungWalked)
		return
	}
	if !slices.Contains(rigorKeys, s) {
		c.badEnum(base+".rigor", fmt.Sprintf("unknown rigor %q", s),
			"use said|pointed|walked|ran|reproduced", rungWalked)
	}
}

func (c *checker) checkSeverity(path string, v any) {
	if v == nil || v == false {
		if v == false {
			c.wrongType(path, "severity must be a string or null", "use critical|important|informational", "important")
		}
		return
	}
	s, ok := v.(string)
	if !ok {
		c.wrongType(path, "severity must be a string or null", "use critical|important|informational", "important")
		return
	}
	if !slices.Contains(reviewKeys, s) {
		c.badEnum(path, fmt.Sprintf("unknown severity %q", s),
			"use critical|important|informational", "important")
	}
}

// checkCategory validates one comment's category without ever refusing: an
// unknown or non-string value warns and reads null, so a taxonomy typo still
// posts. Only null reads untagged without a warning; every other non-string
// (false included) warns exactly once. Absent and null read untagged.
func (c *checker) checkCategory(path string, v any) {
	if v == nil {
		return
	}
	s, ok := v.(string)
	if !ok {
		c.add(c.problem(path, core.ProblemCodeWrongType, core.ProblemLevelWarning,
			"category must be a string or null — storing null (want "+strings.Join(core.CategoryValues, "|")+")",
			"use a published category or omit it", "security"))
		return
	}
	if !slices.Contains(core.CategoryValues, s) {
		c.add(c.problem(path, core.ProblemCodeBadEnum, core.ProblemLevelWarning,
			fmt.Sprintf("unknown category %q — storing null (want %s)", s, strings.Join(core.CategoryValues, "|")),
			"use a published category or omit it", "security"))
	}
}

func (c *checker) checkBrief(base string, v any) {
	if v == nil || v == false {
		return
	}
	_, issues := brief.Check(v, c.hunks)
	for i := range issues {
		p := issues[i].Problem()
		p.Path = base + ".brief" + p.Path
		c.add(p)
	}
}

func (c *checker) checkTriage(v any) {
	if v == nil || v == false {
		return
	}
	items, ok := v.([]any)
	if !ok {
		c.wrongType("$.triage", "triage must be an array",
			"write an array of {sig, status, rationale}", []any{map[string]any{
				fieldSig:         exampleEllipsis,
				fieldStatus:      exampleWontFix,
				problemRationale: exampleEllipsis,
			}})
		return
	}
	for i, item := range items {
		c.checkTriageClaim(i, item)
	}
}

//nolint:revive // one branch per published triage key
func (c *checker) checkTriageClaim(i int, item any) {
	base := fmt.Sprintf("$.triage[%d]", i)
	m, ok := item.(*jq.Obj)
	if !ok {
		c.wrongType(base, "triage entry must be an object", "use {sig, status, rationale}",
			map[string]any{"sig": "...", "status": "wont-fix", "rationale": "..."})
		return
	}
	for _, key := range m.Keys {
		v, _ := m.Get(key)
		switch key {
		case fieldSig:
			c.checkString(base+".sig", v, true, "use a finding sig")
		case fieldStatus:
			c.checkTriageStatus(base+".status", v)
		case problemRationale:
			if v != nil {
				c.checkString(base+"."+problemRationale, v, false, "use a rationale string")
			}
		default:
			c.unknown(base, key, knownTriageKeys)
		}
	}
	if _, ok := m.Get(fieldSig); !ok {
		c.missing(base+".sig", "missing triage sig", "add the finding sig", "...")
	}
	if _, ok := m.Get(fieldStatus); !ok {
		c.missing(base+".status", "missing triage status", "add open|wont-fix|false-positive|deferred", "wont-fix")
	}
}

func (c *checker) checkTriageStatus(path string, v any) {
	s, ok := v.(string)
	if !ok {
		c.wrongType(path, "triage status must be a string", "use open|wont-fix|false-positive|deferred", exampleWontFix)
		return
	}
	switch {
	case s == "addressed":
		c.badEnum(path, "triage cannot claim addressed: it comes only from a VERIFIED claim backed by a verdict verify receipt",
			"claim it in verification.json, or use open|wont-fix|false-positive|deferred", exampleWontFix)
	case !slices.Contains(triageStatuses, s):
		c.badEnum(path, fmt.Sprintf("unknown triage status %q", s),
			"use open|wont-fix|false-positive|deferred", exampleWontFix)
	}
}

// checkCoverage validates the diff-coverage attestation's shape. Range syntax
// and claim-versus-hunk matching stay with internal/core/coverage: a malformed
// range is a warning there, never a schema error here.
func (c *checker) checkCoverage(v any) {
	if v == nil || v == false {
		return
	}
	items, ok := v.([]any)
	if !ok {
		c.wrongType("$.coverage", "coverage must be an array of {file, ranges}",
			"write [{\"file\": \"src/db.ts\", \"ranges\": \"1-240\"}]",
			[]any{map[string]any{"file": "src/db.ts", fieldRanges: "all"}})
		return
	}
	for i, item := range items {
		c.checkCoverageClaim(i, item)
	}
}

func (c *checker) checkCoverageClaim(i int, item any) {
	base := fmt.Sprintf("$.coverage[%d]", i)
	m, ok := item.(*jq.Obj)
	if !ok {
		c.wrongType(base, "coverage entry must be an object", "use {file, ranges}",
			map[string]any{"file": "src/db.ts", fieldRanges: "all"})
		return
	}
	for _, key := range m.Keys {
		v, _ := m.Get(key)
		switch key {
		case fieldFile:
			c.checkString(base+".file", v, true, "use a repo-relative path with hunks in the bundle")
		case fieldRanges:
			c.checkString(base+".ranges", v, false, `use "1-240,300-320", "all", or omit it`)
		default:
			c.unknown(base, key, knownCoverageKeys)
		}
	}
	if _, ok := m.Get(fieldFile); !ok {
		c.missing(base+".file", "missing file", "use a repo-relative path with hunks in the bundle", "src/db.ts")
	}
}

func (c *checker) checkSecuritySummary(v any) {
	if v == nil {
		return
	}
	if _, ok := v.(string); !ok {
		c.wrongType("$.security_summary", "security_summary must be a string", "use a short paragraph", "...")
	}
}

func (c *checker) checkRisk(v any) {
	if v == nil {
		return
	}
	const pathRisk = "$.risk"
	m, ok := v.(*jq.Obj)
	if !ok {
		c.wrongType(pathRisk, "risk must be an object",
			"use {level, rationale, assessed_head}",
			map[string]any{fieldLevel: riskMedium, problemRationale: exampleEllipsis, fieldAssessedHead: "HEAD"})
		return
	}
	assessedHead := c.checkRiskFields(m, pathRisk)
	c.checkMissingRiskFields(m, pathRisk)
	if c.headSHA != "" && c.headSHA != headDirty && c.headSHA != headUnknown && assessedHead != "" && assessedHead != c.headSHA {
		c.add(c.problem(riskPath(pathRisk, fieldAssessedHead), core.ProblemCodeRiskStaleHead, core.ProblemLevelWarning,
			fmt.Sprintf("risk assessed_head %q does not match bundle head %q — marking risk claim stale", assessedHead, c.headSHA),
			fmt.Sprintf("update risk.assessed_head to %q after reviewing the current head", c.headSHA),
			c.headSHA))
	}
}

func riskPath(base, key string) string { return fmt.Sprintf("%s.%s", base, key) }

func (c *checker) checkRiskFields(m *jq.Obj, pathRisk string) string {
	var assessedHead string
	for _, key := range m.Keys {
		val, _ := m.Get(key)
		switch key {
		case fieldLevel:
			c.checkRiskLevel(riskPath(pathRisk, fieldLevel), val)
		case problemRationale:
			c.checkRiskRationale(riskPath(pathRisk, problemRationale), val)
		case fieldAssessedHead:
			assessedHead = c.checkRiskHead(riskPath(pathRisk, fieldAssessedHead), val)
		default:
			c.unknown(pathRisk, key, knownRiskKeys)
		}
	}
	return assessedHead
}

func (c *checker) checkMissingRiskFields(m *jq.Obj, pathRisk string) {
	if _, ok := m.Get(fieldLevel); !ok {
		c.missing(riskPath(pathRisk, fieldLevel), "missing risk level", "use low|medium|high|critical", riskMedium)
	}
	if _, ok := m.Get(problemRationale); !ok {
		c.missing(riskPath(pathRisk, problemRationale), "missing risk rationale", "explain the assessed risk briefly", exampleEllipsis)
	}
	if _, ok := m.Get(fieldAssessedHead); !ok {
		c.missing(riskPath(pathRisk, fieldAssessedHead), "missing risk assessed_head", "record the bundle head SHA", c.headSHA)
	}
}

func (c *checker) checkRiskLevel(path string, v any) {
	s, ok := v.(string)
	if !ok {
		c.wrongType(path, "risk level must be a string", "use low|medium|high|critical", riskMedium)
		return
	}
	if !slices.Contains(riskLevels, s) {
		c.badEnum(path, fmt.Sprintf("unknown risk level %q", s), "use low|medium|high|critical", riskMedium)
	}
}

func (c *checker) checkRiskRationale(path string, v any) {
	s, ok := v.(string)
	if !ok {
		c.wrongType(path, "risk rationale must be a string", "write a concise risk rationale (10-500 characters)", exampleEllipsis)
		return
	}
	n := utf8.RuneCountInString(strings.TrimSpace(s))
	if n < minRiskRationale || n > maxRiskRationale {
		c.outOfRange(path, fmt.Sprintf("risk rationale must be %d-%d characters (got %d)", minRiskRationale, maxRiskRationale, n),
			fmt.Sprintf("write a %d-%d character rationale explaining the risk level", minRiskRationale, maxRiskRationale),
			"Touches auth token verification with added test coverage.")
	}
}

func (c *checker) checkRiskHead(path string, v any) string {
	s, ok := v.(string)
	if !ok {
		c.wrongType(path, "risk assessed_head must be a string", "record the reviewed head SHA", "HEAD")
		return ""
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		c.outOfRange(path, "risk assessed_head must be a non-empty SHA", "record the reviewed head SHA", "HEAD")
		return ""
	}
	return trimmed
}

func invalidJSON(review []byte) *Problem {
	var v any
	err := json.Unmarshal(review, &v)
	if err == nil {
		return nil
	}
	line, col := jsonLineCol(review, err)
	p := Problem{
		Path:    problemRoot,
		Code:    core.ProblemCodeInvalidJSON,
		Level:   core.ProblemLevelError,
		Message: fmt.Sprintf("invalid JSON at %d:%d: %s", line, col, jsonErrorText(err)),
		Fix:     "emit only the JSON object, no code fence, no prose",
		Example: reviewObjectExample(),
	}
	return &p
}

func (c *checker) invalidJSON(err error) {
	line, col := jsonLineCol(nil, err)
	c.add(c.problem(problemRoot, core.ProblemCodeInvalidJSON, core.ProblemLevelError,
		fmt.Sprintf("invalid JSON at %d:%d: %s", line, col, jsonErrorText(err)),
		"emit only the JSON object, no code fence, no prose", reviewObjectExample()))
}

func jsonErrorText(err error) string {
	if syntax, ok := errors.AsType[*json.SyntaxError](err); ok {
		return syntax.Error()
	}
	return err.Error()
}

func jsonLineCol(raw []byte, err error) (int, int) {
	syntax, ok := errors.AsType[*json.SyntaxError](err)
	if !ok || syntax.Offset <= 0 {
		return 1, 1
	}
	offset := int(syntax.Offset)
	offset = min(offset, len(raw))
	line, col := 1, 1
	for i := range offset {
		if raw[i] == '\n' {
			line++
			col = 1
			continue
		}
		col++
	}
	return line, col
}

func reviewObjectExample() map[string]any {
	return map[string]any{
		fieldSchemaVersion: schemaVersion1,
		problemFindings:    []any{},
		problemSummary:     "Reviewed the diff; no defects found.",
	}
}

func findingExample() map[string]any {
	return map[string]any{
		fieldPath: exampleFile, fieldLine: exampleLine, fieldSide: sideRight,
		fieldSeverity: exampleImportant, "claim": exampleEllipsis, "quote": exampleEllipsis, "confidence": "high",
	}
}

func specCheckExample() map[string]any {
	return map[string]any{"item": exampleEllipsis, "status": "met", "evidence": evidenceExample()}
}

func evidenceExample() map[string]any {
	return map[string]any{fieldPath: exampleFile, fieldLine: exampleLine, "quote": exampleEllipsis}
}

func nearest(s string, keys []string) string {
	if len(s) > nearestKeyMax {
		return ""
	}
	best, bestD := "", -1
	for _, key := range keys {
		d := editDistance(s, key)
		if bestD < 0 || d < bestD {
			best, bestD = key, d
		}
	}
	return best
}

//nolint:revive // bounded edit distance
func editDistance(a, b string) int {
	if a == b {
		return 0
	}
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

func (c *checker) checkSources(base string, v any) {
	items, ok := v.([]any)
	if !ok {
		c.wrongType(base+".sources", "sources must be an array", "use an array of source names")
		return
	}
	for _, item := range items {
		if _, ok := item.(string); !ok {
			c.wrongType(base+".sources", "source must be a string", "use a source name")
		}
	}
}

func (c *checker) checkExecutionReference(value any) {
	ref, ok := value.(*jq.Obj)
	if !ok {
		c.wrongType("$.execution", "execution must be an object", "use the coordinator execution reference", nil)
		return
	}
	id, _ := ref.Get("id")
	c.checkFilled("$.execution.id", id, "copy the captured execution id")
	count, _ := ref.Get("finders")
	if n, ok := jq.IntOf(count); !ok || n != 2 {
		c.outOfRange("$.execution.finders", "execution requires two finders", "write 2", 2)
	}
	for _, key := range ref.Keys {
		if key != "id" && key != "finders" {
			c.unknownRoot("execution." + key)
		}
	}
}
