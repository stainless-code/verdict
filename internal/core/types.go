package core

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"

	"github.com/stainless-code/verdict/internal/jq"
)

// Envelope is the single JSON object every --json stdout emits.
type Envelope struct { //nolint:govet // field order is the published property order
	SchemaVersion string          `const:"1"          json:"schema_version"`
	Verb          string          `json:"verb"`
	Repo          string          `json:"repo"`
	Pr            *int            `json:"pr"`
	At            string          `format:"date-time" json:"at"`
	Next          string          `json:"next"`
	Warnings      []string        `json:"warnings"`
	Data          *map[string]any `json:"data"`
	Error         *SchemaError    `anyOf:"null"       json:"error"`
}

// SchemaError is a typed refusal inside the envelope.
type SchemaError struct {
	Code              string      `json:"code"`
	Message           string      `json:"message"`
	Candidates        []Candidate `json:"candidates,omitempty"`
	RetryAt           string      `format:"date-time"                  json:"retry_at,omitempty"`
	Problems          []Problem   `json:"problems,omitempty"`
	ProblemsTruncated int         `json:"problems_truncated,omitempty"`
}

// Candidate is one refusal suggestion (oversize-fetch refusals only).
type Candidate struct {
	Kind       string `json:"kind"`
	Suggestion string `json:"suggestion"`
}

// AnchorsSummary counts kept and moved anchors.
type AnchorsSummary struct {
	Kept  int `json:"kept"  min:"0"`
	Moved int `json:"moved" min:"0"`
}

// FindingsCounts counts the finding states a post reports.
type FindingsCounts struct {
	Open      int `json:"open"      min:"0"`
	Deferred  int `json:"deferred"  min:"0"`
	Addressed int `json:"addressed" min:"0"`
}

// FindingItem is one ranked or merged finding locator.
type FindingItem struct {
	Raw      *jq.Obj `json:"-"`
	Sig      string  `json:"sig"`
	Status   string  `enum:"open|addressed|wont-fix|false-positive|deferred" json:"status"`
	Anchored any     `json:"anchored,omitempty"                              type:"boolean|string|null"`
	Locator  string  `json:"locator,omitempty"`
	Rank     int     `json:"-"`
}

// Wire renders the item in wire order.
func (f *FindingItem) Wire() *jq.Obj {
	if f.Raw == nil {
		return jq.NewObj("locator", f.Locator, "rank", f.Rank)
	}
	o := f.Raw.Clone()
	o.Set("locator", f.Locator)
	o.Set("rank", f.Rank)
	return o
}

// Provenance is the tool_version/prompts_hash/model triple on a run.
type Provenance struct { //nolint:govet // field order is the published property order
	ToolVersion string  `json:"tool_version"`
	PromptsHash string  `json:"prompts_hash"`
	Model       *string `json:"model"`
}

// ReportHead is the fetched/base/live head triple.
type ReportHead struct {
	Fetched *string `json:"fetched"`
	Base    *string `json:"base"`
	Live    *string `json:"live"`
	Stale   bool    `json:"stale"`
}

// ReportVerdict counts statuses across the displayed ranking.
type ReportVerdict struct {
	Open      int `json:"open"      min:"0"`
	Deferred  int `json:"deferred"  min:"0"`
	Addressed int `json:"addressed" min:"0"`
	Terminal  int `json:"terminal"  min:"0"`
}

// ReportCounts counts finding kinds, anchoring, and categories.
type ReportCounts struct { //nolint:govet // field order is the published property order
	Clean            bool           `json:"clean"                        optional:"true"`
	CheckedFiles     int            `json:"checked_files"                min:"0"         optional:"true"`
	Inline           int            `json:"inline"                       min:"0"`
	Section          int            `json:"section"                      min:"0"`
	Anchored         int            `json:"anchored"                     min:"0"`
	Unanchored       int            `json:"unanchored"                   min:"0"`
	ByCategory       map[string]int `json:"by_category"`
	Withheld         int            `json:"withheld,omitempty"           min:"0"         optional:"true"`
	WithheldBySource map[string]int `json:"withheld_by_source,omitempty" optional:"true"`
	BySource         map[string]int `json:"by_source,omitempty"          optional:"true"`
}

// ReportPanel is the panel source plus its member list.
type ReportPanel struct {
	Source  *string `json:"source"`
	Members []any   `json:"members"`
}

// ReportFilters echoes the active status/kind/category filters.
type ReportFilters struct { //nolint:govet // field order is the published property order
	Status          string  `json:"status"`
	Kind            string  `json:"kind"`
	Category        *string `json:"category"`
	IncludeWithheld bool    `json:"include_withheld,omitempty" optional:"true"`
}

// ReportCost is the summed cost rollup carried by report --cost.
type ReportCost struct { //nolint:govet // field order is the published property order
	Runs              int       `json:"runs"                        min:"0"`
	RunsWithCost      int       `json:"runs_with_cost"              min:"0"`
	InputTokens       *int      `json:"input_tokens"                min:"0"`
	OutputTokens      *int      `json:"output_tokens"               min:"0"`
	TotalTokens       *int      `json:"total_tokens"                min:"0"`
	CachedInputTokens *int      `json:"cached_input_tokens"         min:"0"`
	EstUSD            *float64  `json:"est_usd"`
	ByTier            CostTiers `json:"by_tier"`
	Receipts          []any     `json:"receipts,omitempty"`
	MeasuredUSD       *float64  `json:"measured_usd,omitempty"`
	MeasuredReceipts  int       `json:"measured_receipts,omitempty" min:"0"`
	// MeasuredPartialReceipts counts the receipts of runs in which an agent did
	// not say what it cost. With any, MeasuredUSD is the least it was.
	MeasuredPartialReceipts int        `json:"measured_partial_receipts,omitempty" min:"0"`
	Mtd                     *ReportMTD `anyOf:"null"                               json:"mtd,omitempty"`
}

// ReportMTD is the month-to-date spend aggregate carried by report --cost.
type ReportMTD struct {
	// KnownUSD is for all repositories of the user on this computer, and
	// RepositoryUSD the part of the one at hand.
	KnownUSD      *float64 `json:"known_usd,omitempty"`
	RepositoryUSD *float64 `json:"repository_usd,omitempty"`
	// HeldUSD is what reviews at work, or killed, may still cost. RemainingUSD
	// leaves it out, and KnownUSD does not hold it.
	HeldUSD            *float64 `json:"held_usd,omitempty"`
	MonthlyCapUSD      *float64 `json:"monthly_cap_usd,omitempty"`
	RemainingUSD       *float64 `json:"remaining_usd,omitempty"`
	MonthlyRepoCap     *float64 `json:"monthly_repo_cap,omitempty"`
	MonthlyPersonalCap *float64 `json:"monthly_personal_cap,omitempty"`
	Month              string   `json:"month"`
	KnownCount         int      `json:"known_count"`
	UnknownCount       int      `json:"unknown_count"`
}

// CostTiers carries the three named effort-tier rollups.
type CostTiers struct {
	Cheap    CostTier `json:"cheap"`
	Standard CostTier `json:"standard"`
	Deep     CostTier `json:"deep"`
}

// CostTier is one effort tier's token rollup.
type CostTier struct {
	InputTokens  *int `json:"input_tokens"  min:"0"`
	OutputTokens *int `json:"output_tokens" min:"0"`
	TotalTokens  *int `json:"total_tokens"  min:"0"`
	Runs         int  `json:"runs"          min:"0"`
}

// ReportCompliance is the captured-policy compliance view.
type ReportCompliance struct { //nolint:govet // field order is the published property order
	Policy     bool `json:"policy"`
	Verified   bool `json:"verified"`
	Blockers   int  `json:"blockers"`
	Conflicted int  `json:"conflicted"`
	Pending    int  `json:"pending"`
	Gaps       int  `json:"gaps"`
	Satisfied  bool `json:"satisfied"`
}

// RiskInputs carries the deterministic store inputs that feed the risk floor.
type RiskInputs struct { //nolint:govet // field order is the published property order
	OpenCritical    int  `json:"open_critical"              min:"0"`
	OpenImportant   int  `json:"open_important"             min:"0"`
	Deferred        int  `json:"deferred"                   min:"0"`
	Unanchored      int  `json:"unanchored"                 min:"0"`
	UnreviewedFiles *int `json:"unreviewed_files,omitempty" min:"0" optional:"true"`
	StaleHead       bool `json:"stale_head"`
	MissingCoverage bool `json:"missing_coverage"`
}

// ReportRisk is the advisory risk block rendered by report --risk.
type ReportRisk struct { //nolint:govet // field order is the published property order
	Claimed        string     `enum:"unknown|low|medium|high|critical" json:"claimed"`
	Floor          string     `enum:"low|medium|high|critical"         json:"floor"`
	Reported       string     `enum:"unknown|low|medium|high|critical" json:"reported"`
	AssessedHead   *string    `json:"assessed_head,omitempty"          optional:"true"`
	Rationale      *string    `json:"rationale,omitempty"              optional:"true"`
	Inputs         RiskInputs `json:"inputs"`
	ReceiptReasons []string   `json:"receipt_reasons,omitempty"        optional:"true"`
	MaxRisk        *string    `enum:"low|medium|high|critical"         json:"max_risk,omitempty"    optional:"true"`
	Exceeded       bool       `json:"exceeded"`
	GateReason     *string    `enum:"risk-exceeded|risk-unknown"       json:"gate_reason,omitempty" optional:"true"`
	Score          *RiskScore `anyOf:"null"                            json:"score,omitempty"       optional:"true"`
}

// RiskScore is the advisory 0..100 triage score.
type RiskScore struct { //nolint:govet // field order is the published property order
	Value    int          `json:"value"    max:"100" min:"0"`
	Measured int          `json:"measured" max:"4"   min:"0"`
	Reach    RiskReach    `json:"reach"`
	Churn    RiskChurn    `json:"churn"`
	Category RiskCategory `json:"category"`
	Rung     RiskRung     `json:"rung"`
}

// RiskReach is the measured blast radius from impact.json.
type RiskReach struct { //nolint:govet // field order is the published property order
	Measured bool  `json:"measured"`
	Symbols  *int  `json:"symbols,omitempty" min:"0"         optional:"true"`
	Callers  *int  `json:"callers,omitempty" min:"0"         optional:"true"`
	Stale    *bool `json:"stale,omitempty"   optional:"true"`
	Points   int   `json:"points"            max:"100"       min:"0"`
	Weight   int   `json:"weight"            max:"100"       min:"0"`
}

// RiskChurn is the measured diff size from full.diff.
type RiskChurn struct {
	Measured  bool `json:"measured"`
	Files     int  `json:"files"     min:"0"`
	Additions int  `json:"additions" min:"0"`
	Deletions int  `json:"deletions" min:"0"`
	Hunks     int  `json:"hunks"     min:"0"`
	Points    int  `json:"points"    max:"100" min:"0"`
	Weight    int  `json:"weight"    max:"100" min:"0"`
}

// RiskCategory is the worst category among the bundle's open findings.
type RiskCategory struct { //nolint:govet // field order is the published property order
	Measured bool    `json:"measured"`
	Worst    *string `enum:"logic|edge-case|security|performance|accidental-commit|style|docs|other|untagged" json:"worst,omitempty"`
	Open     int     `json:"open"                                                                             min:"0"`
	Points   int     `json:"points"                                                                           max:"100"              min:"0"` //nolint:revive // tag column widened by the published category enum
	Weight   int     `json:"weight"                                                                           max:"100"              min:"0"` //nolint:revive // tag column widened by the published category enum
}

// RiskRung is the weakest evidence rung among the bundle's open findings.
type RiskRung struct { //nolint:govet // field order is the published property order
	Measured bool    `json:"measured"`
	Weakest  *string `enum:"said|pointed|walked|ran|reproduced" json:"weakest,omitempty"`
	Open     int     `json:"open"                               min:"0"`
	Points   int     `json:"points"                             max:"100"                min:"0"`
	Weight   int     `json:"weight"                             max:"100"                min:"0"`
}

// ReportGate is the composed gate result.
type ReportGate struct { //nolint:govet // published wire order: passed before dimensions
	Passed     bool            `json:"passed"`
	Dimensions []GateDimension `json:"dimensions"`
	// Note says what a yes about a local review is a yes to, where that is not
	// all of what is checked out.
	Note string `json:"note,omitempty" optional:"true"`
	// Try is what to do about a dimension when its status alone does not tell.
	Try     map[string]string `json:"-"`
	Restart string            `json:"-"`
	Blocked string            `json:"-"`
	// Unfinished says why the latest reviewer did not finish.
	Unfinished string `json:"-"`
	// Running is true while that reviewer may still be at work.
	Running bool `json:"-"`
	// Unreviewed says which untracked files the review did not see. The
	// coverage dimension carries it too.
	Unreviewed string `json:"-"`
	// HeadAction is what helps when HEAD does not hold what a local review read.
	HeadAction string `json:"-"`
	Resume     bool   `json:"-"`
	// EvidenceIsSpec marks an evidence failure that repeats the spec one.
	EvidenceIsSpec bool `json:"-"`
	// Close is the command that closes the first finding in the way, and
	// Contested says that a second reviewer did not confirm it, which no change
	// to review.json can mend.
	Close     string `json:"-"`
	Contested bool   `json:"-"`
	// CrossOnly says that the evidence lacks a second reviewer's word and
	// nothing else.
	CrossOnly bool `json:"-"`
}

// GateDimension is one gate dimension's verdict.
type GateDimension struct { //nolint:govet // field order is the published property order
	ID     string `enum:"findings|head|coverage|live_threads|compliance|risk|spec|evidence" json:"id"`
	Status string `enum:"pass|fail|skip|unknown"                                            json:"status"`
	Detail string `json:"detail"`
	Count  *int   `json:"count"                                                             min:"0"`
}

// Wire renders the gate result in the published key order.
func (g *ReportGate) Wire() *jq.Obj {
	dims := make([]any, 0, len(g.Dimensions))
	for i := range g.Dimensions {
		dims = append(dims, g.Dimensions[i].wire())
	}
	out := jq.NewObj("passed", g.Passed, "dimensions", dims)
	if g.Note != "" {
		out.Set("note", g.Note)
	}
	return out
}

func (d *GateDimension) wire() *jq.Obj {
	var count any
	if d.Count != nil {
		count = *d.Count
	}
	return jq.NewObj("id", d.ID, "status", d.Status, "detail", d.Detail, "count", count)
}

// ReportData is the report verb's typed --json data profile.
type ReportData struct { //nolint:govet // field order is the published property order
	Receipt             *Truncation              `json:"-"                         receipt:"true"`
	Verification        *PanelSummary            `anyOf:"null"                     json:"verification,omitempty" optional:"true"`
	GeneratedAt         string                   `format:"date-time"               json:"generated_at"`
	Dir                 string                   `json:"dir"`
	Head                ReportHead               `json:"head"`
	Verdict             ReportVerdict            `json:"verdict"`
	QuietByPolicy       []any                    `json:"quiet_by_policy,omitempty" optional:"true"`
	Counts              ReportCounts             `json:"counts"`
	Panel               ReportPanel              `json:"panel"`
	Patch               any                      `json:"patch"`
	Output              *string                  `json:"output"`
	Filters             ReportFilters            `json:"filters"`
	Items               []FindingItem            `json:"items"`
	OrgPack             *OrgPackInfo             `json:"org_pack,omitempty"`
	Cost                *ReportCost              `json:"cost,omitempty"`
	Compare             *ReportCompare           `anyOf:"null"                     json:"compare,omitempty"      optional:"true"`
	Compliance          *ReportCompliance        `json:"compliance,omitempty"`
	Validation          *ValidationData          `json:"validation,omitempty"      optional:"true"`
	Approval            *ApprovalReceipt         `anyOf:"null"                     json:"approval,omitempty"     optional:"true"`
	Risk                *ReportRisk              `json:"risk,omitempty"`
	Replay              *ReportReplay            `anyOf:"null"                     json:"replay,omitempty"       optional:"true"`
	CostRaw             *jq.Obj                  `json:"-"`
	ProvenanceEnabled   bool                     `json:"-"`
	ProvenanceReceipt   *ProvenanceReceipt       `json:"-"`
	ProvenanceTruncated []ProvenanceTruncatedRow `json:"-"`
}

// OrgPackInfo names the central rules pack version that governed one run.
type OrgPackInfo struct {
	Repo    string `json:"repo"`
	Ref     string `json:"ref"`
	Path    string `json:"path"`
	SHA     string `json:"sha,omitempty"`
	Hash    string `json:"hash,omitempty"`
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
}

// ReportReplay is the `report --policy` comparison.
type ReportReplay struct {
	PolicyPath string             `json:"policy_path"`
	Captured   ReportReplaySide   `json:"captured"`
	Candidate  ReportReplaySide   `json:"candidate"`
	Changed    []ReportReplayMove `json:"changed"`
}

// ReportReplaySide is one policy's gate and approval over the stored bundle.
type ReportReplaySide struct {
	Reason     string `json:"reason,omitempty"`
	GatePassed bool   `json:"gate_passed"`
	Approved   bool   `json:"approved"`
}

// ReportReplayMove is one gate dimension whose status the candidate moved.
type ReportReplayMove struct {
	ID     string `json:"id"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// Wire renders the data object in wire order.
func (d *ReportData) Wire() *jq.Obj {
	o := structObj(reflect.ValueOf(d).Elem())
	if d.CostRaw != nil {
		o.Set("cost", d.CostRaw)
	}
	if d.Verification != nil {
		o.Set("verification", d.Verification)
	}
	if d.Validation != nil {
		o.Set("validation", Wire(d.Validation))
	}
	out := d.Receipt.Apply(o)
	applyProvenanceWire(out, d.ProvenanceEnabled, d.ProvenanceReceipt, d.ProvenanceTruncated)
	return out
}

// Wirable lets a type override its reflected wire representation.
type Wirable interface {
	Wire() *jq.Obj
}

// Wire converts a typed value to the ordered jq representation.
func Wire(v any) any {
	if v == nil {
		return nil
	}
	rv := reflect.ValueOf(v)
	if (rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface) && rv.IsNil() {
		return nil
	}
	return wireValue(rv)
}

//nolint:revive,cyclop // one branch per JSON kind keeps the mapping auditable
func wireValue(rv reflect.Value) any {
	if !rv.IsValid() {
		return nil
	}
	if w, ok := wirable(rv); ok {
		return w.Wire()
	}
	if rv.Type() == reflect.TypeFor[*jq.Obj]() {
		if rv.IsNil() {
			return nil
		}
		return rv.Interface()
	}
	if rv.Type() == reflect.TypeFor[jq.Number]() || rv.Type() == reflect.TypeFor[json.Number]() {
		return rv.Interface()
	}
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface:
		if rv.IsNil() {
			return nil
		}
		return wireValue(rv.Elem())
	case reflect.Struct:
		return structObj(rv)
	case reflect.Slice:
		if rv.IsNil() {
			return nil
		}
		out := make([]any, rv.Len())
		for i := range rv.Len() {
			out[i] = wireValue(rv.Index(i))
		}
		return out
	case reflect.Map:
		return mapValue(rv)
	case reflect.String:
		return rv.String()
	case reflect.Bool:
		return rv.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return rv.Uint()
	case reflect.Float32, reflect.Float64:
		return rv.Float()
	default:
		return rv.Interface()
	}
}

func wirable(rv reflect.Value) (Wirable, bool) {
	if w, ok := reflect.TypeAssert[Wirable](rv); ok {
		return w, true
	}
	if rv.CanAddr() {
		return reflect.TypeAssert[Wirable](rv.Addr())
	}
	return nil, false
}

//nolint:revive // the field-tag walk reads clearer inline than behind a helper
func structObj(rv reflect.Value) *jq.Obj {
	o := jq.NewObj()
	for i := range rv.NumField() {
		field := rv.Type().Field(i)
		if field.PkgPath != "" {
			continue
		}
		name, skip, omit := fieldTag(&field)
		if skip {
			continue
		}
		fv := rv.Field(i)
		if omit && emptyValue(fv) {
			continue
		}
		o.Set(name, wireValue(fv))
	}
	return o
}

func fieldTag(field *reflect.StructField) (name string, skip, omit bool) {
	tag := field.Tag.Get("json")
	if tag == "-" {
		return "", true, false
	}
	parts := strings.Split(tag, ",")
	name = parts[0]
	if name == "" {
		return "", true, false
	}
	for _, opt := range parts[1:] {
		if opt == "omitempty" {
			omit = true
		}
	}
	return name, false, omit
}

func emptyValue(rv reflect.Value) bool {
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface:
		return rv.IsNil()
	case reflect.Slice, reflect.Map:
		return rv.Len() == 0
	case reflect.String:
		return rv.Len() == 0
	case reflect.Bool:
		return !rv.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return rv.Uint() == 0
	case reflect.Float32, reflect.Float64:
		return rv.Float() == 0
	default:
		return false
	}
}

func mapValue(rv reflect.Value) any {
	if rv.Type().Key().Kind() != reflect.String {
		return rv.Interface()
	}
	out := make(map[string]any, rv.Len())
	for _, key := range rv.MapKeys() {
		out[key.String()] = wireValue(rv.MapIndex(key))
	}
	return out
}

// RenderEnvelope builds the frozen envelope object.
func RenderEnvelope(verb, repo, pr, at, next string, warnings []string, data any, errObj any) *jq.Obj {
	return jq.NewObj(
		"schema_version", "1",
		"verb", verb,
		"repo", repo,
		"pr", PrJSON(pr),
		"at", at,
		"next", next,
		"warnings", StringValues(warnings),
		"data", data,
		"error", wireValue(reflect.ValueOf(errObj)),
	)
}

// StringValues converts warnings to a non-nil []any JSON array.
func StringValues(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

// PrJSON reads a PR positional as a JSON number, or null.
func PrJSON(pr string) any {
	if isJSONNumber(pr) {
		return jq.Number(pr)
	}
	return nil
}

func isJSONNumber(s string) bool {
	return numberRe.MatchString(s)
}

var numberRe = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)
