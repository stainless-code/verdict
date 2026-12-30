package core

import (
	"github.com/stainless-code/verdict/internal/jq"
)

// PostSummary records the planned or executed PR-level summary comment action.
type PostSummary struct { //nolint:govet // field order is the published property order
	Action         string `enum:"create|update|none|failed" json:"action"`
	CommentID      string `json:"comment_id,omitempty"      optional:"true"`
	URL            string `json:"url,omitempty"             optional:"true"`
	Marker         string `json:"marker,omitempty"          optional:"true"`
	DuplicateCount int    `json:"duplicate_count,omitempty" min:"0"         optional:"true"`
	Note           string `json:"note,omitempty"            optional:"true"`
}

// PostData is the post verb's --json data profile (dry-run and real post).
type PostData struct { //nolint:govet // field order is the published property order
	Rearmed      bool   `json:"rearmed,omitempty"`
	PreviousHead string `json:"previous_head,omitempty"`

	Verification        *PanelSummary            `anyOf:"null"            json:"verification,omitempty" optional:"true"`
	DryRun              bool                     `json:"dry_run"`
	Event               string                   `json:"event"`
	CommitID            string                   `json:"commit_id"`
	Body                PostBody                 `inline:"true"           json:"body"`
	Anchors             AnchorsSummary           `json:"anchors"`
	Suggestions         Suggestions              `inline:"true"           json:"suggestions"`
	Findings            PostFindings             `inline:"true"           json:"findings"`
	Items               []FindingItem            `json:"items"`
	Confidence          *int                     `json:"confidence"       max:"5"                       min:"1"`
	SecuritySummary     *string                  `json:"security_summary"`
	Risk                *RiskClaim               `anyOf:"null"            json:"risk,omitempty"         optional:"true"`
	PayloadHash         string                   `json:"payload_hash"`
	Review              map[string]any           `json:"review,omitempty"`
	Provenance          Provenance               `json:"provenance"       optional:"true"`
	Coverage            *CoverageSummary         `anyOf:"null"            json:"coverage,omitempty"     optional:"true"`
	Withheld            *WithheldSummary         `anyOf:"null"            json:"withheld,omitempty"     optional:"true"`
	Summary             *PostSummary             `anyOf:"null"            json:"summary,omitempty"      optional:"true"`
	Validation          *ValidationData          `anyOf:"null"            json:"validation,omitempty"   optional:"true"`
	ItemsRaw            []any                    `json:"-"`
	ReviewRaw           any                      `json:"-"`
	ProvenanceEnabled   bool                     `json:"-"`
	ProvenanceReceipt   *ProvenanceReceipt       `json:"-"`
	ProvenanceTruncated []ProvenanceTruncatedRow `json:"-"`
	RenderedComments    []RenderedComment        `json:"-"`
	RenderedHash        string                   `json:"-"`
}

// RenderedComment is one comment a real post sends.
type RenderedComment struct {
	Label string
	Text  string
}

// ValidationData is the applied validator pass a post reports.
type ValidationData struct { //nolint:govet // field order is the published property order
	Hash   *string          `json:"hash"`
	Counts ValidationCounts `json:"counts"`
	Mode   string           `enum:"warn|gate" json:"mode"`
	Floors RigorFloors      `json:"floors"`
}

// PostBody is the rendered post body summary.
type PostBody struct { //nolint:govet // field order is the published property order
	Marker  string       `json:"marker"`
	Footer  any          `json:"footer,omitempty"`
	Diagram *PostDiagram `anyOf:"null"            json:"diagram,omitempty" optional:"true"`
}

// PostDiagram is the dry run's behavioral-diagram disposition.
type PostDiagram struct { //nolint:govet // field order is the published property order
	Status   string `enum:"rendered|omitted"    json:"status"`
	Type     string `enum:"sequence|state|flow" json:"type,omitempty"`
	Title    string `json:"title,omitempty"`
	Supplied int    `json:"supplied"            min:"0"`
	Verified int    `json:"verified"            min:"0"`
	Dropped  int    `json:"dropped"             min:"0"`
	Omitted  string `json:"omitted,omitempty"`
}

// Suggestions counts embedded review suggestions.
type Suggestions struct {
	Embedded int `json:"embedded" min:"0"`
}

// PostFindings counts the findings a post reports.
type PostFindings struct { //nolint:govet // field order is the published property order
	Open      int    `json:"open"           min:"0"`
	Deferred  int    `json:"deferred"       min:"0"`
	Addressed int    `json:"addressed"      min:"0"`
	File      string `json:"file,omitempty"`
}

// Post is schemas/post.schema.json: the completed-post record.
type Post struct { //nolint:govet // field order is the published property order
	Rearmed      bool   `json:"rearmed,omitempty"`
	PreviousHead string `json:"previous_head,omitempty"`

	Verification    *PanelSummary  `anyOf:"null"                      json:"verification,omitempty" optional:"true"`
	SchemaVersion   string         `const:"1"                         json:"schema_version"`
	Review          map[string]any `json:"review"`
	Head            string         `json:"head"`
	PostedAt        string         `format:"date-time"                json:"posted_at"`
	Confidence      *int           `json:"confidence,omitempty"       max:"5"                       min:"1"`
	SecuritySummary *string        `json:"security_summary,omitempty"`
	Risk            *RiskClaim     `anyOf:"null"                      json:"risk,omitempty"         optional:"true"`
	ToolVersion     string         `json:"tool_version,omitempty"`
	PromptsHash     string         `json:"prompts_hash,omitempty"`
	Model           *string        `json:"model,omitempty"`
	PatchID         *string        `json:"patch_id,omitempty"`
	PatchIDKind     string         `json:"patch_id_kind,omitempty"`
	Forced          []ForcedPost   `json:"forced,omitempty"`

	Withheld            []WithheldCapability `json:"withheld,omitempty"`
	SecretShapesAllowed []string             `json:"secret_shapes_allowed,omitempty"`
	PostMinSeverity     *string              `enum:"critical|important|informational" json:"post_min_severity,omitempty"`
	BelowFloorExcluded  int                  `json:"below_floor_excluded,omitempty"   min:"0"`
	PostFloorScoped     []FloorScope         `json:"post_floor_scoped,omitempty"`

	ValidationHash   *string          `json:"validation_hash"   optional:"true"`
	ValidationCounts ValidationCounts `json:"validation_counts" optional:"true"`
	ValidationMode   string           `enum:"warn|gate"         json:"validation_mode"          optional:"true"`
	RigorFloors      RigorFloors      `json:"rigor_floors"      optional:"true"`
	Coverage         *CoverageSummary `anyOf:"null"             json:"coverage,omitempty"       optional:"true"`
	ChunkCoverage    *ChunkCoverage   `anyOf:"null"             json:"chunk_coverage,omitempty" optional:"true"`

	Evidence   *EvidenceReceipt `anyOf:"null"                 json:"evidence,omitempty" optional:"true"`
	SpecChecks []SpecCheck      `json:"spec_checks,omitempty"`
	Summary    *PostSummary     `anyOf:"null"                 json:"summary,omitempty"  optional:"true"`
	ReviewRaw  any              `json:"-"`
}

// FloorScope is one path-scoped severity floor that withheld a finding.
type FloorScope struct {
	Path  string `json:"path"`
	Floor string `enum:"critical|important|informational" json:"floor"`
}

// ForcedPost is one explicit --force bypass recorded in post.json.
type ForcedPost struct { //nolint:govet // field order is the published property order
	Reason         string   `json:"reason"`
	PatchID        *string  `json:"patch_id,omitempty"`
	PreviousBundle *string  `json:"previous_bundle,omitempty"`
	PreviousHead   *string  `json:"previous_head,omitempty"`
	Sigs           []string `json:"sigs,omitempty"`
	Detail         string   `json:"detail,omitempty"`
}

// WithheldCapability is one capability the host could not carry for the post
// that landed.
type WithheldCapability struct {
	Capability     string `json:"capability"`
	Reason         string `json:"reason"`
	RequestedEvent string `json:"requested_event,omitempty"`
}

// Wire renders the post data object in wire order.
//
//nolint:revive // the two shell construction orders branch in one place
func (d *PostData) Wire() *jq.Obj {
	items := d.ItemsRaw
	if items == nil {
		items = findingSummariesWire(d.Items)
	}
	review := d.ReviewRaw
	if review == nil && d.Review != nil {
		review = d.Review
	}
	body := d.Body.Wire(d.DryRun)
	provenance := Wire(&d.Provenance)
	if d.DryRun {
		pairs := d.leadPairs(body)
		o := jq.NewObj(append(pairs,
			"confidence", Wire(d.Confidence),
			"security_summary", Wire(d.SecuritySummary),
			"items", items,
			"payload_hash", d.PayloadHash,
			"provenance", provenance,
		)...)
		if d.Risk != nil {
			o.Set("risk", d.Risk)
		}
		if d.Summary != nil {
			o.Set("summary", d.Summary)
		}
		applyProvenanceWire(o, d.ProvenanceEnabled, d.ProvenanceReceipt, d.ProvenanceTruncated)
		setPostValidationWire(o, d.Validation)
		return o
	}
	pairs := d.leadPairs(body)
	o := jq.NewObj(append(pairs,
		"items", items,
		"confidence", Wire(d.Confidence),
		"security_summary", Wire(d.SecuritySummary),
		"payload_hash", d.PayloadHash,
	)...)
	if d.Risk != nil {
		o.Set("risk", d.Risk)
	}
	if review != nil {
		o.Set("review", review)
	}
	if d.Rearmed {
		o.Set("rearmed", true)
		o.Set("previous_head", d.PreviousHead)
	}
	if d.Summary != nil {
		o.Set("summary", d.Summary)
	}
	o.Set("provenance", provenance)
	applyProvenanceWire(o, d.ProvenanceEnabled, d.ProvenanceReceipt, d.ProvenanceTruncated)
	setPostValidationWire(o, d.Validation)
	return o
}

func setPostValidationWire(o *jq.Obj, v *ValidationData) {
	if v == nil {
		return
	}
	o.Set("validation", jq.NewObj(
		"hash", v.Hash, "counts", v.Counts, "mode", v.Mode, "floors", v.Floors))
}

func (d *PostData) leadPairs(body *jq.Obj) []any {
	pairs := []any{
		"dry_run", d.DryRun,
		"event", d.Event,
		"commit_id", d.CommitID,
		keyBody, body,
		"anchors", jq.NewObj("kept", d.Anchors.Kept, "moved", d.Anchors.Moved),
		"suggestions", jq.NewObj("embedded", d.Suggestions.Embedded),
		"findings", d.Findings.Wire(),
	}
	if d.Verification != nil {
		pairs = append(pairs, "verification", d.Verification)
	}
	pairs = appendCoverageWire(pairs, d.Coverage)
	if d.Withheld != nil {
		pairs = append(pairs, "withheld", d.Withheld)
	}
	return pairs
}

// Wire renders the post body.
func (b *PostBody) Wire(dryRun bool) *jq.Obj {
	if dryRun {
		return jq.NewObj("marker", b.Marker, "footer", b.Footer, "diagram", b.Diagram)
	}
	return jq.NewObj("marker", b.Marker)
}

// Wire renders the post findings tally.
func (f *PostFindings) Wire() *jq.Obj {
	o := jq.NewObj("open", f.Open, "deferred", f.Deferred, "addressed", f.Addressed)
	if f.File != "" {
		o.Set("file", f.File)
	}
	return o
}

// Wire renders the post receipt in wire order.
func (p *Post) Wire() *jq.Obj {
	review := p.ReviewRaw
	if review == nil && p.Review != nil {
		review = p.Review
	}
	o := jq.NewObj(
		"schema_version", p.SchemaVersion,
		"review", review,
		"head", p.Head,
		"posted_at", p.PostedAt,
		"confidence", Wire(p.Confidence),
		"security_summary", Wire(p.SecuritySummary),
		"tool_version", p.ToolVersion,
		"prompts_hash", p.PromptsHash,
		"model", Wire(p.Model),
	)
	setRearmWire(o, p.Rearmed, p.PreviousHead)
	setPostPatchWire(o, p)
	setPostTailWire(o, p)
	return o
}

func setPostTailWire(o *jq.Obj, p *Post) {
	if p.Forced != nil {
		o.Set("forced", p.Forced)
	}
	setPostWithheldWire(o, p)
	setPostSecretWire(o, p)
	setPostFloorWire(o, p)
	if p.Verification != nil {
		o.Set("verification", p.Verification)
	}
	if p.Risk != nil {
		o.Set("risk", p.Risk)
	}
	setPostCoverageWire(o, p)
	setValidationWire(o, p.ValidationHash, p.ValidationCounts, p.ValidationMode, p.RigorFloors)
}

func setPostCoverageWire(o *jq.Obj, p *Post) {
	if p.Coverage != nil {
		o.Set("coverage", p.Coverage)
	}
	if p.ChunkCoverage != nil {
		o.Set("chunk_coverage", p.ChunkCoverage)
	}
	if p.Evidence != nil {
		o.Set("evidence", p.Evidence)
	}
	if p.SpecChecks != nil {
		o.Set("spec_checks", p.SpecChecks)
	}
	if p.Summary != nil {
		o.Set("summary", p.Summary)
	}
}

func setPostWithheldWire(o *jq.Obj, p *Post) {
	if p.Withheld != nil {
		o.Set("withheld", p.Withheld)
	}
}

func setPostSecretWire(o *jq.Obj, p *Post) {
	if p.SecretShapesAllowed != nil {
		o.Set("secret_shapes_allowed", p.SecretShapesAllowed)
	}
}

func setPostFloorWire(o *jq.Obj, p *Post) {
	if p.PostMinSeverity != nil {
		o.Set("post_min_severity", *p.PostMinSeverity)
	}
	if p.PostMinSeverity != nil || p.BelowFloorExcluded > 0 {
		o.Set("below_floor_excluded", p.BelowFloorExcluded)
	}
	if len(p.PostFloorScoped) > 0 {
		o.Set("post_floor_scoped", p.PostFloorScoped)
	}
}

func setValidationWire(o *jq.Obj, hash *string, counts ValidationCounts, mode string, floors RigorFloors) {
	o.Set("validation_hash", hash)
	o.Set("validation_counts", counts)
	o.Set("validation_mode", mode)
	o.Set("rigor_floors", floors)
}

func setPostPatchWire(o *jq.Obj, p *Post) {
	if p.PatchID != nil {
		o.Set("patch_id", *p.PatchID)
	}
	if p.PatchIDKind != "" {
		o.Set("patch_id_kind", p.PatchIDKind)
	}
}

func findingSummariesWire(items []FindingItem) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, jq.NewObj(
			"sig", item.Sig,
			"status", item.Status,
			"anchored", item.Anchored,
			"locator", item.Locator,
		))
	}
	return out
}

func appendCoverageWire(pairs []any, c *CoverageSummary) []any {
	if c == nil {
		return pairs
	}
	return append(pairs, "coverage", c)
}

// WithheldSummary counts policy silence and findings without a severity.
type WithheldSummary struct {
	ByReason   map[string]int `json:"by_reason"`
	Total      int            `json:"total"      min:"0"`
	Unlabelled int            `json:"unlabelled" min:"0"`
}

func setRearmWire(o *jq.Obj, rearmed bool, previous string) {
	if rearmed {
		o.Set("rearmed", true)
		o.Set("previous_head", previous)
	}
}
