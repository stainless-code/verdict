package recordcore

import "github.com/stainless-code/verdict/internal/core"

// Flags carries the record verb's resolved options. An empty CostPanel with
// CostNames set means the repair reads the panel the bundle pinned, and
// refuses when there is none.
type Flags struct {
	CostPanel []string `json:"-"`
	CostNames bool     `json:"-"`
	// RequireCoverage refuses an absent or partial diff-coverage
	// attestation; --force never bypasses it.
	RequireCoverage bool
}

// Request is the record service invocation.
type Request struct {
	core.ReadRequest
	Effective core.Effective
	Warnings  []string
	// RepoLayerRoot is the checkout a local bundle's freshness check reads when
	// the bundle lives somewhere else. Empty reads RepoRoot.
	RepoLayerRoot string `json:"-"`
	Flags         Flags
	DryRun        bool `json:"dry_run"`
	Strict        bool `json:"-"`
}

// Response carries the record verb's typed --json data profile, the
// warnings, and the envelope's next step.
type Response struct { //nolint:govet // field grouping documents the response surface
	Repo     string
	Pr       string
	At       string
	Data     *core.RecordData
	Body     string `json:"-"`
	Warnings []string
	Next     string
}
