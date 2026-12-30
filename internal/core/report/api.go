package reportcore

import "github.com/stainless-code/verdict/internal/core"

// Flags carries the resolved report options.
type Flags struct {
	Coverage        string `enum:"require|warn"                                                            json:"-"`
	Status          string `enum:"all|open|addressed|wont-fix|false-positive|deferred"`
	Kind            string `enum:"all|inline|section"`
	Category        string `enum:"logic|edge-case|security|performance|accidental-commit|style|docs|other"`
	Output          string
	Sarif           string
	Check           string `enum:"critical|important|informational" json:"-"`
	Compare         string
	Live            string `enum:"auto|strict|skip"         json:"-"`
	MaxRisk         string `enum:"low|medium|high|critical" json:"-"`
	Policy          string `json:"-"`
	IncludeWithheld bool
	Cost            bool
	Completeness    bool `json:"-"`
	Provenance      bool
	Risk            bool
	CompareSet      bool `json:"-"`
	Validation      bool `json:"-"`
}

// Request is the report service invocation.
type Request struct { //nolint:govet // request grouping; the struct is one call, not a hot array
	core.ReadRequest
	Flags        Flags
	Effective    core.Effective
	Warnings     []string
	OverridesDir string `json:"-"`
	JSONOnly     bool   `json:"-"`
}

// Response carries the report's typed data, warnings, and render inputs.
type Response struct { //nolint:govet // field grouping documents the response surface
	Repo     string
	Pr       string
	At       string
	Data     *core.ReportData
	Warnings []string
	Next     string
	Human    []string
	// Blocking says which findings a failed gate stands on, and Dismiss how one
	// of them is closed as no real problem.
	Blocking   []string
	Dismiss    string
	Gate       *core.ReportGate
	GateFailed bool
	Output     *core.FileArtifact
	Sarif      *core.FileArtifact
}
