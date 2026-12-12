package core

// CorpusCase is one benchmark corpus manifest: a PR bundle with the ground
// truth its review output is graded against.
type CorpusCase struct {
	SchemaVersion string           `const:"1"                       json:"schema_version"`
	ID            string           `json:"id"`
	Kind          string           `enum:"seeded|real|control"      json:"kind"`
	Language      string           `json:"language,omitempty"`
	LineTolerance *int             `json:"line_tolerance,omitempty" min:"0"`
	Provenance    CorpusProvenance `json:"provenance"`
	Bugs          []CorpusBug      `json:"bugs"`
}

// CorpusProvenance records where a corpus case came from.
type CorpusProvenance struct {
	Kind      string `enum:"seeded|real"          json:"kind"`
	Injected  string `json:"injected,omitempty"`
	Repo      string `json:"repo,omitempty"`
	PR        *int   `json:"pr,omitempty"`
	BaseSHA   string `json:"base_sha,omitempty"`
	HeadSHA   string `json:"head_sha,omitempty"`
	FixCommit string `json:"fix_commit,omitempty"`
	Source    string `json:"source,omitempty"`
	Note      string `json:"note,omitempty"`
}

// CorpusBug is one known defect a review is expected to report.
type CorpusBug struct { //nolint:govet // field order is the published property order
	Path      string   `json:"path"`
	Line      int      `json:"line"                             min:"1"`
	Kind      string   `json:"kind"`
	Severity  string   `enum:"critical|important|informational" json:"severity"`
	Keywords  []string `json:"keywords,omitempty"`
	AlsoLines []int    `items_min:"1"                           json:"also_lines,omitempty"`
	Note      string   `json:"note,omitempty"`
}
