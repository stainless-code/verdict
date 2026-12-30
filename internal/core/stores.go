package core

import (
	"encoding/json"

	"github.com/stainless-code/verdict/internal/codeplace"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/repro"
)

const reproductionKey = "reproduction"

const (
	keyAnchored = "anchored"
	keyStatus   = "status"
	keyCategory = "category"
	keyBody     = "body"
)

// Review is schemas/review.schema.json: the agent-written findings-only
// review input.
type Review struct { //nolint:govet // field order is the published property order
	Execution       *ExecutionReference `anyOf:"null"                      json:"execution,omitempty"`
	SchemaVersion   string              `enum:"1|2"                        json:"schema_version"`
	Findings        []Finding           `json:"findings"`
	SpecChecks      []SpecCheck         `json:"spec_checks,omitempty"`
	Receipts        []Receipt           `json:"receipts,omitempty"`
	Summary         string              `json:"summary,omitempty"          maxLength:"2000"`
	Resolved        []string            `json:"resolved,omitempty"`
	Triage          []TriageClaim       `json:"triage,omitempty"`
	Coverage        []CoverageClaim     `json:"coverage,omitempty"`
	Chunks          []string            `json:"chunks,omitempty"`
	Suppressed      []Suppression       `json:"suppressed,omitempty"`
	Risk            *RiskClaim          `anyOf:"null"                      json:"risk,omitempty"      optional:"true"`
	SecuritySummary *string             `json:"security_summary,omitempty"`
	Diagram         *ReviewDiagram      `anyOf:"null"                      json:"diagram,omitempty"   optional:"true"`
}

// ReviewDiagram is the optional behavioral diagram a review supplies.
type ReviewDiagram struct {
	Type  string        `json:"type"`
	Title string        `json:"title,omitempty"`
	Nodes []DiagramNode `json:"nodes"`
	Edges []DiagramEdge `json:"edges,omitempty"`
}

// DiagramNode is one actor, state, or step.
type DiagramNode struct {
	ID       string       `json:"id"`
	Label    string       `json:"label"`
	Evidence SpecEvidence `json:"evidence"`
}

// DiagramEdge is one transition between two nodes, anchored to its own line.
type DiagramEdge struct {
	From     string       `json:"from"`
	To       string       `json:"to"`
	Label    string       `json:"label,omitempty"`
	Evidence SpecEvidence `json:"evidence"`
}

// Reproduction names a bundle-relative source and its rerun command.
type Reproduction struct {
	Path    string `json:"path"`
	Command string `json:"command" maxLength:"4096" minLength:"1"`
}

// Finding is one agent claim with the code evidence verdict can check.
type Finding struct {
	Reproduction *Reproduction `anyOf:"null" json:"reproduction,omitempty"`

	Path       string    `json:"path"`
	StartLine  *int      `json:"start_line,omitempty"`
	Suggestion *string   `json:"suggestion,omitempty"`
	Lens       string    `json:"lens,omitempty"                                                          maxLength:"64"            pattern:"^[a-z0-9][a-z0-9-]{0,63}$"` //nolint:revive // the wire contract needs the full lens grammar on one tag line
	Brief      *Brief    `anyOf:"null"                                                                   json:"brief,omitempty"`
	Sources    *[]string `json:"sources,omitempty"`
	KB         *[]string `json:"kb,omitempty"`
	Side       string    `enum:"RIGHT|LEFT"                                                              json:"side,omitempty"`
	Severity   string    `enum:"critical|important|informational"                                        json:"severity"`
	Claim      string    `json:"claim"                                                                   minLength:"1"`
	Quote      string    `json:"quote"                                                                   minLength:"1"`
	Confidence string    `enum:"high|medium|low"                                                         json:"confidence"`
	Rigor      string    `enum:"said|pointed|walked|ran|reproduced"                                      json:"rigor,omitempty"`
	Category   string    `enum:"logic|edge-case|security|performance|accidental-commit|style|docs|other" json:"category,omitempty"`
	Line       int       `json:"line"`
}

// SpecCheck is one quoted specification item and its code evidence.
type SpecCheck struct {
	FindingSig string       `json:"finding_sig,omitempty"`
	Item       string       `json:"item"                   minLength:"1"`
	Status     string       `enum:"met|violated|unmet|n/a" json:"status"`
	Note       string       `json:"note,omitempty"         maxLength:"500"`
	Evidence   SpecEvidence `json:"evidence,omitzero"      optional:"true"`
}

// SpecEvidence is the code location quoted for one spec check.
type SpecEvidence struct {
	Path  string `json:"path"`
	Quote string `json:"quote" minLength:"1"`
	Line  int    `json:"line"`
}

// Receipt is one quoted line proving a changed hunk was read.
type Receipt struct {
	Hunk  string `json:"hunk"  minLength:"1"`
	Quote string `json:"quote" minLength:"1"`
}

// RiskClaim is the agent-assessed risk summary.
type RiskClaim struct {
	Level        string `enum:"low|medium|high|critical" json:"level"`
	Rationale    string `json:"rationale"`
	AssessedHead string `json:"assessed_head"`
	Stale        bool   `json:"stale,omitempty"          optional:"true"`
}

// Wire names and literals the finding decode reads.
const (
	fieldVerification = "verification"
	fieldQuote        = "quote"
	fieldPanel        = "panel"
	quoteUnverified   = "unverified"
)

// CoverageClaim is one diff-coverage attestation entry.
type CoverageClaim struct {
	File   string `json:"file"`
	Ranges string `json:"ranges,omitempty"`
}

// TriageClaim is one status claim in review.json input.
type TriageClaim struct {
	Sig       string `json:"sig"`
	Status    string `enum:"open|wont-fix|false-positive|deferred" json:"status"`
	Rationale string `json:"rationale"`
}

// FindingEntry is one merged finding in findings.json. Place is where its lines
// are in the reviewed version of the file. ReportedAs is its name in the last
// recorded review where that is not the sig, and "none" when that review gave
// the sig to another finding. Reviewed is the code that review read.
type FindingEntry struct { //nolint:govet // field order is the published property order
	Reproduction    *repro.Receipt `anyOf:"null" json:"reproduction,omitempty"`
	reproductionRaw *jq.Obj        `json:"-"`

	Sig              string           `json:"sig"`
	SigVersion       string           `const:"1"                                      json:"sig_version"`
	Kind             string           `enum:"inline|section"                          json:"kind"`
	Path             any              `json:"path,omitempty"                          type:"string|null"`
	Heading          any              `json:"heading,omitempty"                       type:"string|null"`
	Line             any              `json:"line,omitempty"                          type:"integer|null"`
	Side             any              `json:"side,omitempty"                          type:"string|null"`
	Anchored         any              `json:"anchored,omitempty"                      type:"boolean|string|null"`
	Body             string           `json:"body,omitempty"`
	Suggestion       *string          `json:"suggestion,omitempty"`
	Lens             string           `json:"lens,omitempty"                          maxLength:"64"                     pattern:"^[a-z0-9][a-z0-9-]{0,63}$"` //nolint:revive // the wire contract needs the full lens grammar on one tag line
	Brief            *Brief           `anyOf:"null"                                   json:"brief,omitempty"`
	Sources          *[]string        `json:"sources,omitempty"`
	KB               *[]string        `json:"kb,omitempty"`
	InBounds         any              `json:"inBounds,omitempty"                      type:"boolean|null"`
	Rigor            any              `enum:"said|pointed|walked|ran|reproduced|null" json:"rigor,omitempty"`
	RigorSource      string           `enum:"model|default|verified"                  json:"rigor_source,omitempty"`
	Severity         any              `enum:"critical|important|informational|null"   json:"severity,omitempty"`
	Category         any              `json:"category,omitempty"`
	Withheld         *Withheld        `anyOf:"null"                                   json:"withheld,omitempty"`
	CategorySet      bool             `json:"-"`
	Quote            string           `json:"quote,omitempty"`
	FinderConfidence string           `enum:"high|medium|low"                         json:"finder_confidence,omitempty"`
	Status           string           `json:"status"`
	FirstSeen        string           `json:"firstSeen"`
	LastSeen         string           `json:"lastSeen"`
	Rationale        string           `json:"rationale,omitempty"`
	Verification     *Verify          `anyOf:"null"                                   json:"verification,omitempty"`
	Confidence       string           `enum:"single|confirmed|contested"              json:"confidence,omitempty"`
	TriagedAt        string           `json:"triagedAt,omitempty"`
	TriagedBy        string           `json:"triagedBy,omitempty"`
	Source           string           `json:"source,omitempty"                        optional:"true"`
	Tool             string           `json:"tool,omitempty"                          optional:"true"`
	RuleID           string           `json:"rule_id,omitempty"                       optional:"true"`
	Fingerprint      string           `json:"fingerprint,omitempty"                   optional:"true"`
	Place            *codeplace.Place `anyOf:"null"                                   json:"place,omitempty"`
	ReportedAs       string           `json:"reported_as,omitempty"                   optional:"true"`
	Reviewed         *ReviewedCode    `anyOf:"null"                                   json:"reviewed,omitempty"`
	Proposal         *Proposal        `anyOf:"null"                                   json:"proposal,omitempty"`
	History          []HistoryEvent   `json:"history"`
	Extra            *jq.Obj          `json:"-"`
}

// ReviewedCode is what the review recorded last read of a finding's file. A
// decision is about that code, whatever was fetched since.
type ReviewedCode struct {
	// State is what was reviewed, and File the version of the file in it.
	State string `json:"state"`
	File  string `json:"file"`
	// Lines says that the finding's lines were in the file.
	Lines bool `json:"lines"`
}

// Proposal is a status that the reviewing agent claims in triage[]. It counts
// for nothing until a person settles the finding.
type Proposal struct {
	Status    string `enum:"open|wont-fix|false-positive|deferred" json:"status"`
	Rationale string `json:"rationale"`
	At        string `json:"at"`
}

// Verify is the evidence standing of one finding.
type Verify struct {
	Cross *CrossVerification `anyOf:"null"                         json:"cross,omitempty"`
	Quote string             `enum:"unchecked|verified|unverified" json:"quote"`
	Panel []Verification     `json:"panel,omitempty"`
}

// ApprovalReceipt is the verdict-computed approval decision.
type ApprovalReceipt struct {
	Reason       string   `json:"reason"`
	Tier         string   `enum:"critical|important|informational" json:"tier"`
	GatingSigs   []string `json:"gating_sigs"`
	Clauses      []string `json:"clauses,omitempty"`
	Approved     bool     `json:"approved"`
	Insufficient bool     `json:"insufficient,omitempty"`
}

// Brief is the per-finding repair brief.
type Brief struct {
	Sites     []BriefSite `json:"sites,omitempty"`
	Outcome   string      `json:"outcome"`
	Approach  string      `json:"approach,omitempty"`
	Questions []string    `json:"questions,omitempty"`
}

// BriefSite is one affected site.
type BriefSite struct { //nolint:govet // field order is the published property order
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}

// HistoryEvent is one append-only findings history entry.
type HistoryEvent struct { //nolint:govet // field order is the published property order
	At       string     `json:"at"`
	Event    string     `enum:"reported|claim|reopened|revalidation|addressed|triaged|withheld|validation|reported-again|proposed" json:"event"` //nolint:revive // the wire contract needs every event on one tag line
	Actor    string     `json:"actor,omitempty"`
	Note     string     `json:"note,omitempty"`
	SHA      string     `json:"sha,omitempty"`
	State    string     `json:"state,omitempty"`
	File     string     `json:"file,omitempty"`
	Lines    bool       `json:"lines,omitempty"`
	Severity string     `json:"severity,omitempty"`
	KBCredit []KBCredit `json:"kb_credit,omitempty"`
}

// KBCredit is one knowledge-base credit carried on a history event.
type KBCredit struct {
	Rule string `json:"rule"`
	To   string `json:"to"`
}

// Repair is one safe review.json rewrite NormalizeReview applied.
type Repair struct {
	Code string `enum:"enum-synonym|key-alias|normalized-extracted|normalized-fence|normalized-trivia|scalar-to-array" json:"code"`
	Path string `json:"path"`
}

// RecordData is the record verb's --json data profile.
type RecordData struct { //nolint:govet // field order is the published property order
	Dir             string           `json:"dir"`
	Anchors         AnchorsSummary   `json:"anchors"`
	Findings        RecordFindings   `inline:"true"                json:"findings"`
	Confidence      *int             `json:"confidence"            max:"5"                       min:"1"`
	SecuritySummary *string          `json:"security_summary"`
	Risk            *RiskClaim       `anyOf:"null"                 json:"risk,omitempty"         optional:"true"`
	Verification    *PanelSummary    `anyOf:"null"                 json:"verification,omitempty" optional:"true"`
	Items           []FindingItem    `json:"items"`
	DryRun          bool             `json:"dry_run,omitempty"`
	Check           *CheckSummary    `anyOf:"null"                 json:"check,omitempty"`
	Coverage        *CoverageSummary `anyOf:"null"                 json:"coverage,omitempty"     optional:"true"`
	Approval        *ApprovalReceipt `anyOf:"null"                 json:"approval,omitempty"     optional:"true"`
	Evidence        *EvidenceReceipt `anyOf:"null"                 json:"evidence,omitempty"     optional:"true"`
	SpecChecks      []SpecCheck      `json:"spec_checks,omitempty"`
	Receipts        []Receipt        `json:"receipts,omitempty"`
	Normalized      any              `json:"normalized,omitempty"  type:"object"`
	Repairs         []Repair         `json:"repairs,omitempty"`
	ConfidenceRaw   any              `json:"-"`
	ItemsRaw        []any            `json:"-"`
}

// RecordFindings counts the findings a record run merged.
type RecordFindings struct { //nolint:govet // field order is the published property order
	Open      int    `json:"open"      min:"0"`
	Deferred  int    `json:"deferred"  min:"0"`
	Addressed int    `json:"addressed" min:"0"`
	File      string `json:"file"`
}

// CoverageSummary is the stored read receipt for the share of changed lines
// the agent attested.
type CoverageSummary struct {
	Percent  *int `json:"percent"`
	Attested int  `json:"attested" min:"0"`
	Total    int  `json:"total"    min:"0"`
	Files    int  `json:"files"    min:"0"`
	Exempt   int  `json:"exempt"   min:"0"`
	Gaps     int  `json:"gaps"     min:"0"`
}

// ChunkCoverage is a chunked bundle's stored attestation.
type ChunkCoverage struct {
	Attested int `json:"attested" min:"0"`
	Total    int `json:"total"    min:"0"`
}

// Record is schemas/record.schema.json: the completed-record artifact.
type Record struct { //nolint:govet // field order is the published property order
	SchemaVersion    string           `const:"1"                         json:"schema_version"`
	Status           string           `json:"status"`
	Head             string           `json:"head"`
	DiffSHA256       string           `json:"diff_sha256"`
	Reviewed         string           `json:"reviewed,omitempty"`
	ReviewSHA256     string           `json:"review_sha256,omitempty"`
	RecordedAt       string           `format:"date-time"                json:"recorded_at"`
	Findings         int              `json:"findings"                   min:"0"`
	Open             int              `json:"open"                       min:"0"`
	Confidence       *int             `json:"confidence,omitempty"       max:"5"                         min:"1"`
	SecuritySummary  *string          `json:"security_summary,omitempty"`
	Risk             *RiskClaim       `anyOf:"null"                      json:"risk,omitempty"           optional:"true"`
	ToolVersion      string           `json:"tool_version,omitempty"`
	PromptsHash      string           `json:"prompts_hash,omitempty"`
	Model            *string          `json:"model,omitempty"`
	Author           *AuthorRef       `anyOf:"null"                      json:"author"`
	ReviewModels     []string         `json:"review_models"`
	PatchID          *string          `json:"patch_id,omitempty"`
	PatchIDKind      string           `json:"patch_id_kind,omitempty"`
	Repairs          []Repair         `json:"repairs,omitempty"`
	Verification     *PanelSummary    `anyOf:"null"                      json:"verification,omitempty"   optional:"true"`
	Coverage         *CoverageSummary `anyOf:"null"                      json:"coverage,omitempty"       optional:"true"`
	ChunkCoverage    *ChunkCoverage   `anyOf:"null"                      json:"chunk_coverage,omitempty" optional:"true"`
	ValidationHash   *string          `json:"validation_hash"`
	ValidationCounts ValidationCounts `json:"validation_counts"`
	ValidationMode   string           `enum:"warn|gate"                  json:"validation_mode"`
	RigorFloors      RigorFloors      `json:"rigor_floors"`
	Approval         *ApprovalReceipt `anyOf:"null"                      json:"approval,omitempty"       optional:"true"`
	Evidence         *EvidenceReceipt `anyOf:"null"                      json:"evidence,omitempty"       optional:"true"`
	SpecChecks       []SpecCheck      `json:"spec_checks,omitempty"`
	Receipts         []Receipt        `json:"receipts,omitempty"`
	ConfidenceRaw    any              `json:"-"`
}

// Wire renders one finding entry in wire order.
func (e *FindingEntry) Wire() *jq.Obj {
	var o *jq.Obj
	if e.Kind == "section" {
		o = e.wireSection()
	} else {
		o = e.wireInline()
	}
	if e.reproductionRaw != nil {
		o.Set(reproductionKey, e.reproductionRaw.Clone())
	} else if e.Reproduction != nil {
		o.Set(reproductionKey, e.Reproduction)
	}
	o.Set("sig", e.Sig)
	o.Set("sig_version", e.SigVersion)
	o.Set("firstSeen", e.FirstSeen)
	o.Set("lastSeen", e.LastSeen)
	if e.Withheld != nil {
		o.Set("withheld", e.Withheld)
	}
	o.Set(keyStatus, e.Status)
	o.Set("rationale", e.Rationale)
	wireTail(e, o)
	return o
}

func wireLens(e *FindingEntry, o *jq.Obj) {
	if e.Lens != "" {
		o.Set("lens", e.Lens)
	}
}

func verificationWire(v *Verify) *jq.Obj {
	o := jq.NewObj("quote", v.Quote)
	if len(v.Panel) == 0 {
		return o
	}
	panel := make([]any, len(v.Panel))
	for i := range v.Panel {
		panel[i] = panelEntryWire(&v.Panel[i])
	}
	o.Set("panel", panel)
	return o
}

func panelEntryWire(v *Verification) *jq.Obj {
	o := jq.NewObj("model", v.Model)
	if v.Provider != "" {
		o.Set("provider", v.Provider)
	}
	o.Set("verdict", v.Verdict)
	o.Set("evidence", v.Evidence)
	if v.At != "" {
		o.Set("at", v.At)
	}
	return o
}

func wireTail(e *FindingEntry, o *jq.Obj) {
	wireVerificationAndTriage(e, o)
	wireProvenance(e, o)
	wirePlace(e, o)
	wireLens(e, o)
	o.Set("history", historyWire(e.History))
	wireExtra(e, o)
}

func wireVerificationAndTriage(e *FindingEntry, o *jq.Obj) {
	if e.Sources != nil {
		o.Set("sources", kbWire(e.Sources))
	}
	if e.Verification != nil {
		o.Set("verification", verificationWire(e.Verification))
	}
	if e.Confidence != "" {
		o.Set("confidence", e.Confidence)
	}
	if e.Kind == "section" {
		o.Set("kb", kbWire(e.KB))
	}
	if e.TriagedAt != "" {
		o.Set("triagedAt", e.TriagedAt)
	}
	if e.TriagedBy != "" {
		o.Set("triagedBy", e.TriagedBy)
	}
}

func wireProvenance(e *FindingEntry, o *jq.Obj) {
	if e.Source != "" {
		o.Set("source", e.Source)
	}
	if e.Tool != "" {
		o.Set("tool", e.Tool)
	}
	if e.RuleID != "" {
		o.Set("rule_id", e.RuleID)
	}
	if e.Fingerprint != "" {
		o.Set("fingerprint", e.Fingerprint)
	}
}

const (
	keyPlace      = "place"
	keyReportedAs = "reported_as"
	keyReviewed   = "reviewed"
	keyProposal   = "proposal"
	keyLine       = "line"
	keyAt         = "at"
)

func wirePlace(e *FindingEntry, o *jq.Obj) {
	if e.Place != nil {
		o.Set(keyPlace, PlaceWire(e.Place))
	}
	if e.ReportedAs != "" {
		o.Set(keyReportedAs, e.ReportedAs)
	}
	if e.Reviewed != nil {
		o.Set(keyReviewed, e.Reviewed.Wire())
	}
	if e.Proposal != nil {
		o.Set(keyProposal, jq.NewObj(keyStatus, e.Proposal.Status, "rationale", e.Proposal.Rationale, keyAt, e.Proposal.At))
	}
}

// PlaceWire is place as findings.json holds it.
func PlaceWire(place *codeplace.Place) *jq.Obj {
	return jq.NewObj("file", place.File, "lines", place.Lines, "above", place.Above, "below", place.Below,
		"up", place.Up, "down", place.Down, "before", place.Before, "after", place.After, "rest", place.Rest,
		keyLine, place.Line, "span", place.Span,
		"alone", place.Alone, "whole", place.Whole)
}

// Wire is the code as findings.json holds it.
func (c *ReviewedCode) Wire() *jq.Obj {
	return jq.NewObj("state", c.State, "file", c.File, "lines", c.Lines)
}

// ReviewedCodeOf reads what the review recorded last read of a finding's file,
// nil when an older version recorded it.
func ReviewedCodeOf(entry *jq.Obj) *ReviewedCode {
	code := decodeField[ReviewedCode](entry, keyReviewed)
	if code == nil || code.State == "" {
		return nil
	}
	return code
}

// PlaceOf reads a stored finding's place, nil when it has none to go by.
func PlaceOf(entry *jq.Obj) *codeplace.Place {
	place := decodeField[codeplace.Place](entry, keyPlace)
	if place == nil || place.Line < 1 || place.Span < 1 || place.Lines == "" {
		return nil
	}
	return place
}

func decodeField[T any](entry *jq.Obj, key string) *T {
	value, ok := entry.Get(key)
	if !ok || value == nil {
		return nil
	}
	var out T
	if err := json.Unmarshal([]byte(jq.PrettyOrdered(value)), &out); err != nil {
		return nil
	}
	return &out
}

func wireExtra(e *FindingEntry, o *jq.Obj) {
	if e.Extra == nil {
		return
	}
	for _, k := range e.Extra.Keys {
		if !o.Has(k) {
			v, _ := e.Extra.Get(k)
			o.Set(k, v)
		}
	}
}

func (e *FindingEntry) wireSection() *jq.Obj {
	o := jq.NewObj(
		"kind", e.Kind,
		"heading", e.Heading,
		keyAnchored, e.Anchored,
		"body", e.Body,
	)
	if e.RigorSource != "" {
		o.Set("rigor_source", e.RigorSource)
	}
	o.Set("severity", e.Severity)
	o.Set(keyCategory, nil)
	return o
}

func (e *FindingEntry) wireInline() *jq.Obj {
	o := jq.NewObj(
		"kind", e.Kind,
		"path", e.Path,
		"side", e.Side,
		"line", e.Line,
		keyAnchored, e.Anchored,
		"body", e.Body,
		"suggestion", strOrNull(e.Suggestion),
		"kb", kbWire(e.KB),
		"inBounds", e.InBounds,
		"rigor", e.Rigor,
	)
	if e.RigorSource != "" {
		o.Set("rigor_source", e.RigorSource)
	}
	o.Set("severity", e.Severity)
	if e.Category != nil || e.CategorySet {
		o.Set(keyCategory, e.Category)
	}
	briefWire(e.Brief, o)
	return o
}

func briefWire(b *Brief, o *jq.Obj) {
	if b != nil && !o.Has("brief") {
		o.Set("brief", b.Wire())
	}
}

// Wire renders the brief in the published key order.
func (b *Brief) Wire() *jq.Obj {
	o := jq.NewObj("sites", briefSitesWire(b.Sites), "outcome", b.Outcome)
	if b.Approach != "" {
		o.Set("approach", b.Approach)
	}
	if b.Questions != nil {
		o.Set("questions", stringList(b.Questions))
	}
	return o
}

func briefSitesWire(sites []BriefSite) []any {
	out := make([]any, 0, len(sites))
	for _, site := range sites {
		s := jq.NewObj("path", site.Path)
		if site.Line != nil {
			s.Set("line", *site.Line)
		}
		out = append(out, s)
	}
	return out
}

// Wire renders one history event in wire order.
func (e *HistoryEvent) Wire() *jq.Obj {
	o := jq.NewObj("at", e.At, "event", e.Event)
	if e.Actor != "" || e.Note != "" || e.SHA != "" {
		o.Set("actor", e.Actor)
		o.Set("note", e.Note)
		o.Set("sha", e.SHA)
	}
	if e.KBCredit != nil {
		o.Set("kb_credit", kbCreditWire(e.KBCredit))
	}
	return o
}

// Wire renders one knowledge-base credit in wire order.
func (c *KBCredit) Wire() *jq.Obj {
	return jq.NewObj("rule", c.Rule, "to", c.To)
}

// Wire renders the record data object in wire order.
func (d *RecordData) Wire() *jq.Obj {
	items := d.ItemsRaw
	if items == nil {
		items = findingItemsWire(d.Items)
	}
	o := jq.NewObj(
		"dir", d.Dir,
		"anchors", jq.NewObj(
			"kept", d.Anchors.Kept,
			"moved", d.Anchors.Moved,
		),
		"findings", jq.NewObj(
			"open", d.Findings.Open,
			"deferred", d.Findings.Deferred,
			"addressed", d.Findings.Addressed,
			"file", d.Findings.File,
		),
		"confidence", d.ConfidenceRaw,
		"security_summary", strOrNull(d.SecuritySummary),
	)
	if d.Risk != nil {
		o.Set("risk", d.Risk)
	}
	if d.Verification != nil {
		o.Set("verification", d.Verification)
	}
	setRecordApproval(o, d)
	setRecordTailWire(o, d, items)
	return o
}

func setRecordApproval(o *jq.Obj, d *RecordData) {
	if d.Verification != nil && d.Verification.Finders != nil {
		o.Set("approval", d.Approval)
	}
}

func setRecordTailWire(o *jq.Obj, d *RecordData, items any) {
	if d.Coverage != nil {
		o.Set("coverage", d.Coverage)
	}
	o.Set("items", items)
	if d.DryRun {
		o.Set("dry_run", true)
	}
	if d.Check != nil {
		o.Set("check", d.Check)
	}
	if d.Normalized != nil {
		o.Set("normalized", d.Normalized)
	}
	if d.Repairs != nil {
		o.Set("repairs", d.Repairs)
	}
	if d.Evidence != nil {
		o.Set("evidence", d.Evidence)
	}
}

func findingItemsWire(items []FindingItem) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, jq.NewObj(
			"sig", item.Sig,
			keyStatus, item.Status,
			keyAnchored, item.Anchored,
			"locator", item.Locator,
		))
	}
	return out
}

// Wire renders the record artifact in wire order.
func (r *Record) Wire() *jq.Obj {
	o := jq.NewObj(
		"schema_version", r.SchemaVersion,
		"status", r.Status,
		"head", r.Head,
		"diff_sha256", r.DiffSHA256,
		"review_sha256", r.ReviewSHA256,
		"recorded_at", r.RecordedAt,
		"findings", r.Findings,
		"open", r.Open,
		"confidence", r.ConfidenceRaw,
		"security_summary", strOrNull(r.SecuritySummary),
		"tool_version", r.ToolVersion,
		"prompts_hash", r.PromptsHash,
		"model", strOrNull(r.Model),
	)
	o.Set("author", authorWire(r.Author))
	o.Set("review_models", StringValues(r.ReviewModels))
	wireRecordEdits(r, o)
	wireRecordEvidence(r, o)
	wireRecordDecision(r, o)
	return o
}

func wireRecordEdits(r *Record, o *jq.Obj) {
	if r.Risk != nil {
		o.Set("risk", r.Risk)
	}
	if r.PatchID != nil {
		o.Set("patch_id", *r.PatchID)
	}
	if r.PatchIDKind != "" {
		o.Set("patch_id_kind", r.PatchIDKind)
	}
	if len(r.Repairs) > 0 {
		o.Set("repairs", r.Repairs)
	}
}

func wireRecordEvidence(r *Record, o *jq.Obj) {
	if r.Reviewed != "" {
		o.Set("reviewed", r.Reviewed)
	}
	if r.Verification != nil {
		o.Set("verification", r.Verification)
	}
	if r.Coverage != nil {
		o.Set("coverage", r.Coverage)
	}
	if r.ChunkCoverage != nil {
		o.Set("chunk_coverage", r.ChunkCoverage)
	}
}

func wireRecordDecision(r *Record, o *jq.Obj) {
	o.Set("validation_hash", r.ValidationHash)
	o.Set("validation_counts", r.ValidationCounts)
	o.Set("validation_mode", r.ValidationMode)
	o.Set("rigor_floors", r.RigorFloors)
	if r.Approval != nil {
		o.Set("approval", r.Approval)
	}
	if r.Evidence != nil {
		o.Set("evidence", r.Evidence)
	}
	if r.SpecChecks != nil {
		o.Set("spec_checks", r.SpecChecks)
	}
	if len(r.Receipts) > 0 {
		o.Set("receipts", r.Receipts)
	}
}

func authorWire(a *AuthorRef) any {
	if a == nil {
		return nil
	}
	return a
}

func strOrNull(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func kbWire(kb *[]string) any {
	if kb == nil {
		return nil
	}
	out := make([]any, 0, len(*kb))
	for _, id := range *kb {
		out = append(out, id)
	}
	return out
}

func historyWire(events []HistoryEvent) []any {
	out := make([]any, 0, len(events))
	for i := range events {
		out = append(out, events[i].Wire())
	}
	return out
}

func kbCreditWire(credits []KBCredit) []any {
	out := make([]any, 0, len(credits))
	for _, c := range credits {
		out = append(out, c.Wire())
	}
	return out
}

var findingKeys = map[string]bool{
	"sig": true, "sig_version": true, "kind": true, "path": true,
	"heading": true, "line": true, "side": true, keyAnchored: true,
	keyBody: true, "suggestion": true, "kb": true, "sources": true, "inBounds": true,
	"lens": true, "quote": true, "finder_confidence": true, "verification": true,
	"rigor": true, "rigor_source": true, "severity": true, keyCategory: true, keyStatus: true, "firstSeen": true,
	"lastSeen": true, "rationale": true, "triagedAt": true, "triagedBy": true,
	"source": true, "tool": true, "rule_id": true, "fingerprint": true,
	"history": true, reproductionKey: true,
	keyPlace: true, keyReportedAs: true, keyReviewed: true, keyProposal: true,
}

// FindingEntryOf decodes one ordered store entry into the typed shape.
func FindingEntryOf(obj *jq.Obj) *FindingEntry {
	e := &FindingEntry{}
	if obj == nil {
		return e
	}
	entryLocator(e, obj)
	entryOptions(e, obj)
	entryStamps(e, obj)
	entryExtra(e, obj)
	return e
}

func entryLocator(e *FindingEntry, obj *jq.Obj) {
	e.Kind, _ = fieldString(obj, "kind")
	e.Path, _ = obj.Get("path")
	e.Heading, _ = obj.Get("heading")
	e.Line, _ = obj.Get(keyLine)
	e.Side, _ = obj.Get("side")
	e.Anchored, _ = obj.Get(keyAnchored)
	if b, _ := obj.Get("body"); b != nil {
		e.Body = jq.StrOf(b)
	}
}

func entryOptions(e *FindingEntry, obj *jq.Obj) {
	e.Suggestion = fieldOptString(obj, "suggestion")
	e.KB = fieldOptStrings(obj, "kb")
	e.Sources = fieldOptStrings(obj, "sources")
	e.InBounds, _ = obj.Get("inBounds")
	e.Rigor, _ = obj.Get("rigor")
	e.RigorSource, _ = fieldString(obj, "rigor_source")
	e.Severity, _ = obj.Get("severity")
	e.Category, _ = obj.Get(keyCategory)
	e.CategorySet = obj.Has(keyCategory)
	e.Lens, _ = fieldString(obj, "lens")
	e.Quote, _ = fieldString(obj, "quote")
	e.FinderConfidence, _ = fieldString(obj, "finder_confidence")
	e.Verification = verifyOf(obj)
	e.Reproduction = reproductionOf(obj)
	if raw, ok := obj.Get(reproductionKey); ok {
		if ordered, ok := raw.(*jq.Obj); ok {
			e.reproductionRaw = ordered.Clone()
		}
	}
	e.Source, _ = fieldString(obj, "source")
	e.Tool, _ = fieldString(obj, "tool")
	e.RuleID, _ = fieldString(obj, "rule_id")
	e.Fingerprint, _ = fieldString(obj, "fingerprint")
	e.Place = PlaceOf(obj)
	e.ReportedAs, _ = fieldString(obj, keyReportedAs)
	e.Reviewed = ReviewedCodeOf(obj)
	e.Proposal = decodeField[Proposal](obj, keyProposal)
}

func entryStamps(e *FindingEntry, obj *jq.Obj) {
	e.Sig, _ = fieldString(obj, "sig")
	e.SigVersion, _ = fieldString(obj, "sig_version")
	e.Status, _ = fieldString(obj, keyStatus)
	e.FirstSeen, _ = fieldString(obj, "firstSeen")
	e.LastSeen, _ = fieldString(obj, "lastSeen")
	if r, _ := obj.Get("rationale"); r != nil {
		e.Rationale = jq.StrOf(r)
	}
	if t, _ := obj.Get("triagedAt"); t != nil {
		e.TriagedAt = jq.StrOf(t)
	}
	if t, _ := obj.Get("triagedBy"); t != nil {
		e.TriagedBy = jq.StrOf(t)
	}
	e.History = historyOf(obj)
}

func entryExtra(e *FindingEntry, obj *jq.Obj) {
	for _, k := range obj.Keys {
		if !findingKeys[k] {
			if e.Extra == nil {
				e.Extra = jq.NewObj()
			}
			v, _ := obj.Get(k)
			e.Extra.Set(k, v)
		}
	}
}

func verifyOf(obj *jq.Obj) *Verify {
	v, ok := obj.Get(fieldVerification)
	if !ok || v == nil {
		return nil
	}
	m, isObj := v.(*jq.Obj)
	if !isObj {
		return nil
	}
	out := &Verify{}
	out.Quote, _ = fieldString(m, fieldQuote)
	if out.Quote == "" {
		out.Quote = quoteUnverified
	}
	panel, _ := m.Get(fieldPanel)
	out.Panel = decodePanel(panel)
	return out
}

func decodePanel(panel any) []Verification {
	var out []Verification
	for _, item := range jq.Elements(panel) {
		raw, err := json.Marshal(item)
		if err != nil {
			continue
		}
		var result Verification
		if json.Unmarshal(raw, &result) == nil {
			out = append(out, result)
		}
	}
	return out
}

func fieldString(obj *jq.Obj, key string) (string, bool) {
	v, _ := obj.Get(key)
	s, ok := v.(string)
	return s, ok
}

func fieldOptString(obj *jq.Obj, key string) *string {
	v, _ := obj.Get(key)
	if v == nil {
		return nil
	}
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

func fieldOptStrings(obj *jq.Obj, key string) *[]string {
	v, _ := obj.Get(key)
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		s, ok := item.(string)
		if !ok {
			return nil
		}
		out = append(out, s)
	}
	return &out
}

func historyOf(obj *jq.Obj) []HistoryEvent {
	v, _ := obj.Get("history")
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]HistoryEvent, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(*jq.Obj)
		if !ok || m == nil {
			continue
		}
		out = append(out, historyEventOf(m))
	}
	return out
}

func historyEventOf(m *jq.Obj) HistoryEvent {
	e := HistoryEvent{}
	e.At, _ = fieldString(m, keyAt)
	e.Event, _ = fieldString(m, "event")
	if v, _ := m.Get("actor"); v != nil {
		e.Actor = jq.StrOf(v)
	}
	if v, _ := m.Get("note"); v != nil {
		e.Note = jq.StrOf(v)
	}
	if v, _ := m.Get("sha"); v != nil {
		e.SHA = jq.StrOf(v)
	}
	if v, _ := m.Get("kb_credit"); v != nil {
		e.KBCredit = kbCreditOf(v)
	}
	return e
}

func kbCreditOf(v any) []KBCredit {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]KBCredit, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(*jq.Obj)
		if !ok || m == nil {
			continue
		}
		rule, _ := fieldString(m, "rule")
		to, _ := fieldString(m, "to")
		out = append(out, KBCredit{Rule: rule, To: to})
	}
	return out
}

// Suppression requests policy withholding with an auditable reason.
type Suppression struct { //nolint:govet // published property order
	Path        string  `json:"path"`
	Source      string  `enum:"exclusion|agent"        json:"source"`
	Reason      string  `json:"reason"`
	ExclusionID string  `json:"exclusion_id,omitempty"`
	Sig         string  `json:"sig,omitempty"`
	Line        *int    `json:"line,omitempty"`
	Category    *string `json:"category,omitempty"`
}

// Withheld records policy silence independently of a finding's status.
type Withheld struct {
	Source      string `enum:"exclusion|agent|below-severity|validation" json:"source"`
	Reason      string `json:"reason"`
	ExclusionID string `json:"exclusion_id,omitempty"`
	At          string `json:"at"`
}

// ExecutionReference prevents automatic work from downgrading to manual.
type ExecutionReference struct {
	ID      string `json:"id"      minLength:"1"`
	Finders int    `json:"finders" max:"2"       min:"2"`
}

// CrossVerification prevents a quote stamp from replacing assigned checks.
type CrossVerification struct {
	ExecutionID string       `json:"execution_id"`
	Status      string       `enum:"confirmed|contested|pending" json:"status"`
	Origins     []string     `json:"origins"`
	Expected    []string     `json:"expected"`
	Checks      []CrossCheck `json:"checks"`
}

// CrossCheck keeps quote standing separate from the checker's opinion.
type CrossCheck struct {
	Quote       *CrossQuote `anyOf:"null"                          json:"quote,omitempty"`
	Checker     string      `json:"checker"`
	Verdict     string      `enum:"confirmed|refuted|insufficient" json:"verdict"`
	QuoteStatus string      `enum:"verified|unverified"            json:"quote_status"`
	Evidence    string      `json:"evidence"`
}

// CrossQuote retains the checker quote independently of its explanation.
type CrossQuote struct {
	Path string `json:"path"`
	Side string `enum:"LEFT|RIGHT" json:"side"`
	Text string `json:"text"`
	Line int    `json:"line"       min:"1"`
}

func reproductionOf(obj *jq.Obj) *repro.Receipt {
	return decodeField[repro.Receipt](obj, reproductionKey)
}
