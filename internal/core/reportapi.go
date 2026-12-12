package core

import "github.com/stainless-code/verdict/internal/jq"

// FileArtifact is one requested output file the adapter must write.
type FileArtifact struct {
	Path    string
	Content []byte
}

// NextRequest is the next service invocation.
type NextRequest struct { //nolint:govet // field order is the published property order
	ReadRequest
	Status    string `enum:"all|open|addressed|wont-fix|false-positive|deferred"`
	Coverage  bool
	Effective Effective
	Warnings  []string
}

// NextResponse carries the top actionable finding or the unreadable-store
// classification.
type NextResponse struct { //nolint:govet // field grouping documents the response surface
	Receipt         *Truncation
	Repo            string
	Pr              string
	At              string
	Status          string
	Warnings        []string
	Item            *FindingItem
	StoreUnreadable bool
	ReportRefusal   *RefusalError
	Coverage        *CoverageReport
	Human           string
}

// CoverageGap is one file's unattested changed-line ranges.
type CoverageGap struct {
	File   string `json:"file"`
	Ranges string `json:"ranges"`
}

// CoverageReport is `next --coverage`'s data.
type CoverageReport struct { //nolint:govet // field order is the published property order
	Percent    *int          `anyOf:"null"      json:"percent"`
	Attested   int           `json:"attested"   min:"0"`
	Total      int           `json:"total"      min:"0"`
	Files      int           `json:"files"      min:"0"`
	Exempt     int           `json:"exempt"     min:"0"`
	Chunked    bool          `json:"chunked"`
	Unattested []CoverageGap `json:"unattested"`
}

// ShowRequest is the show service invocation.
type ShowRequest struct {
	ReadRequest
	Sig      string
	Warnings []string
}

// ShowResponse carries one full finding record, its read-only repair
// directive, and the envelope fields.
type ShowResponse struct { //nolint:govet // field grouping documents the response surface
	Receipt  *Truncation
	Repo     string
	Pr       string
	At       string
	Warnings []string
	Item     *FindingItem
	Fix      *ShowFix
}

// ShowFix is the per-finding repair directive emitted beside data.item.
type ShowFix struct { //nolint:govet // field order is the published property order
	Sig        string      `json:"sig"`
	Status     string      `json:"status"`
	Severity   *string     `enum:"critical|important|informational|null" json:"severity"`
	Files      []string    `json:"files"`
	Locator    string      `json:"locator"`
	Suggestion *string     `json:"suggestion"`
	Brief      *Brief      `anyOf:"null"                                 json:"brief"`
	VerifyHint *VerifyHint `anyOf:"null"                                 json:"verify_hint"`
	Caution    string      `json:"caution"`
}

// VerifyHint is the exact rerun command recorded for this finding.
type VerifyHint struct {
	VerifyCmd string `json:"verifyCmd"`
}

// Wire renders the fix block in the published key order.
func (f *ShowFix) Wire() *jq.Obj {
	o := jq.NewObj(
		"sig", f.Sig,
		"status", f.Status,
		"severity", nullableString(f.Severity),
		"files", stringList(f.Files),
		"locator", f.Locator,
		"suggestion", nullableString(f.Suggestion),
	)
	if f.Brief == nil {
		o.Set("brief", nil)
	} else {
		o.Set("brief", f.Brief.Wire())
	}
	if f.VerifyHint == nil {
		o.Set("verify_hint", nil)
	} else {
		o.Set("verify_hint", f.VerifyHint.Wire())
	}
	o.Set("caution", f.Caution)
	return o
}

// Wire renders the rerun hint in the published key order.
func (h *VerifyHint) Wire() *jq.Obj {
	return jq.NewObj("verifyCmd", h.VerifyCmd)
}

func nullableString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func stringList(values []string) any {
	out := make([]any, 0, len(values))
	for _, value := range values {
		out = append(out, value)
	}
	return out
}
