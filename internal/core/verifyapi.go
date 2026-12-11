package core

import (
	"reflect"

	"github.com/stainless-code/verdict/internal/jq"
)

// ValidationReceipt is the tool-produced deep-validation record for one plan
// group.
type ValidationReceipt struct { //nolint:govet // field order is the published property order
	SchemaVersion    string   `json:"schema_version"`
	Run              string   `json:"run"`
	InputsSHA256     string   `json:"inputs_sha256"`
	Group            string   `json:"group"`
	ReviewedHead     string   `json:"reviewed_head"`
	Tree             string   `json:"tree"`
	RepoRoot         string   `json:"repo_root"`
	Command          string   `json:"command"`
	At               string   `json:"at"`
	OutputTail       string   `json:"output_tail"`
	Exit             int      `json:"exit"`
	TimedOut         bool     `json:"timed_out"`
	Sandboxed        bool     `json:"sandboxed,omitempty"`
	Status           string   `json:"status"`
	Failure          string   `json:"failure,omitempty"`
	Passed           bool     `json:"passed"`
	SandboxMechanism string   `json:"sandbox_mechanism,omitempty"`
	Shared           []string `json:"shared,omitempty"`
	EnvAllowlist     []string `json:"env_allowlist,omitempty"`
}

// The verify statuses.
const (
	VerifyFreshPass = "fresh-pass"
	VerifyFail      = "fail"
	VerifyStale     = "stale"
	VerifyUnproven  = "unproven"
)

// VerifyRun is one row of verify-history.json.
type VerifyRun struct { //nolint:govet // field order is the published property order
	At                 string   `json:"at"`
	Group              string   `json:"group,omitempty"`
	Command            string   `json:"command"`
	Sig                string   `json:"sig,omitempty"`
	Tree               string   `json:"tree"`
	Status             string   `json:"status"`
	Rerun              bool     `json:"rerun,omitempty"`
	Exit               *int     `json:"exit,omitempty"`
	TimedOut           bool     `json:"timed_out,omitempty"`
	Sandboxed          bool     `json:"sandboxed,omitempty"`
	SandboxMechanism   string   `json:"sandbox_mechanism,omitempty"`
	SandboxUnixSockets bool     `json:"sandbox_unix_sockets,omitempty"`
	EnvAllowlist       []string `json:"env_allowlist,omitempty"`
	Shared             []string `json:"shared,omitempty"`
}

// VerifyHistory is verify-history.json: the bundle's recorded runs.
type VerifyHistory struct { //nolint:govet // field order is the published property order
	SchemaVersion string      `json:"schema_version"`
	Dropped       int         `json:"dropped"`
	Runs          []VerifyRun `json:"runs"`
}

// VerifyCheck is one recorded check's outcome under verify --rerun.
type VerifyCheck struct { //nolint:govet // field order is the published property order
	Group   string `json:"group,omitempty"`
	Command string `json:"command"`
	Status  string `enum:"fresh-pass|fail|stale" json:"status"`

	Exit             *int     `json:"exit,omitempty"`
	TimedOut         bool     `json:"timedOut,omitempty"`
	Tree             string   `json:"tree,omitempty"`
	RecordedTree     string   `json:"recordedTree"`
	SandboxMechanism string   `json:"sandboxMechanism,omitempty"`
	Stale            string   `json:"stale,omitempty"`
	PostureDiffers   []string `json:"postureDiffers,omitempty"`
}

// VerifyReceipt is the tool-only record of one patch-path verify run.
type VerifyReceipt struct { //nolint:govet // field order is the published property order
	SchemaVersion    string   `json:"schema_version"`
	Command          string   `json:"command"`
	Sig              string   `json:"sig,omitempty"`
	Tree             string   `json:"tree,omitempty"`
	At               string   `json:"at"`
	Shared           []string `json:"shared,omitempty"`
	Sandboxed        bool     `json:"sandboxed,omitempty"`
	SandboxMechanism string   `json:"sandbox_mechanism,omitempty"`
	EnvAllowlist     []string `json:"env_allowlist,omitempty"`
	Exit             int      `json:"exit"`
	TimedOut         bool     `json:"timed_out"`
}

// VerifyData is the verify verb's --json data profile.
type VerifyData struct { //nolint:govet // field order is the published property order
	Exit             int    `json:"exit"`
	TimedOut         bool   `json:"timedOut"`
	OutputTail       string `json:"outputTail"`
	Patch            string `json:"patch"`
	Group            string `json:"group,omitempty"`
	Head             string `json:"head,omitempty"`
	Tree             string `json:"tree,omitempty"`
	Receipt          string `json:"receipt,omitempty"`
	Sandboxed        bool   `json:"sandboxed,omitempty"`
	SandboxMechanism string `json:"sandboxMechanism,omitempty"`

	Shared []string      `json:"shared,omitempty"`
	Status string        `enum:"fresh-pass|fail|stale" json:"status,omitempty"`
	Checks []VerifyCheck `json:"checks,omitempty"`
}

// Wire renders the data object in wire order.
func (d *VerifyData) Wire() *jq.Obj {
	return structObj(reflect.ValueOf(d).Elem())
}
