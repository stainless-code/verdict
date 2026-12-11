package loopcore

import "github.com/stainless-code/verdict/internal/core"

// Stop reasons, one per way a loop ends. A pass and a --print render exit 0,
// an operator cancel exits 3, every other reason exits 1.
const (
	StopPass        = "pass"
	StopMaxRounds   = "max-rounds"
	StopTimeout     = "timeout"
	StopCostBudget  = "cost-budget"
	StopNoProgress  = "no-progress"
	StopAgentFailed = "agent-failed"
	StopRefused     = "refused"
	// StopPlanned is a --print render's outcome: nothing ran.
	StopPlanned = "planned"
)

// Phase names, as the plan and the human render spell them.
const (
	PhaseFetch  = "fetch"
	PhaseReview = "review"
	PhaseRecord = "record"
	PhaseGate   = "gate"
	PhaseFix    = "fix"
	PhaseVerify = "verify"
)

// Data is the loop's --json data profile and the body of summary.json.
type Data struct { //nolint:govet // field order is the published property order
	Passed      bool       `json:"passed"`
	Stop        string     `enum:"pass|max-rounds|timeout|cost-budget|no-progress|agent-failed|refused|planned" json:"stop"`
	Agent       string     `json:"agent"`
	MaxRounds   int        `json:"max_rounds"                                                                   min:"1"`
	MaxSeverity string     `enum:"critical|important|informational"                                             json:"max_severity"`
	TimeoutS    int        `json:"timeout_s"                                                                    min:"1"`
	MaxCostUSD  *float64   `json:"max_cost_usd"                                                                 min:"0"`
	CostUSD     *float64   `json:"cost_usd"                                                                     min:"0"`
	ElapsedMS   int64      `json:"elapsed_ms"                                                                   min:"0"`
	Output      *string    `json:"output"`
	Refusal     *Refusal   `anyOf:"null"                                                                        json:"refusal"`
	Plan        []PlanStep `json:"plan"`
	Rounds      []Round    `json:"rounds"`
}

// Round is one round's receipt (round-N.json); a phase that never ran leaves
// its observation null.
type Round struct { //nolint:govet // field order is the published property order
	Round     int      `json:"round"      min:"1"`
	Bundle    string   `json:"bundle"`
	StartedAt string   `json:"started_at"`
	EndedAt   string   `json:"ended_at"`
	Open      *int     `json:"open"       min:"0"`
	OpenSigs  []string `json:"open_sigs"`
	Gate      *bool    `json:"gate"`
	CostUSD   *float64 `json:"cost_usd"   min:"0"`
	Fix       *Fix     `anyOf:"null"      json:"fix"`
	Refusal   *Refusal `anyOf:"null"      json:"refusal"`
}

// Fix is the fix phase's receipt.
type Fix struct {
	Verify *Verify `anyOf:"null" json:"verify"`
}

// Verify is the `verdict verify` receipt the fix phase kept.
type Verify struct { //nolint:govet // field order is the published property order
	Exit     *int     `json:"exit"`
	TimedOut bool     `json:"timed_out"`
	Refusal  *Refusal `anyOf:"null"     json:"refusal"`
}

// Refusal is a composed verb's typed refusal, carried as it was raised.
type Refusal struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// PlanStep is one command the loop runs, rendered as its CLI equivalent.
type PlanStep struct { //nolint:govet // field order is the published property order
	Round int      `json:"round"                                  min:"1"`
	Phase string   `enum:"fetch|review|record|gate|fix|verify"    json:"phase"`
	When  string   `enum:"always|gate-failed|verify-cmd-declared" json:"when"`
	Argv  []string `json:"argv"`
	// Sandbox is the review step's OS-sandbox posture; absent on other steps.
	Sandbox *core.RunSandbox `anyOf:"null" json:"sandbox,omitempty"`
}
