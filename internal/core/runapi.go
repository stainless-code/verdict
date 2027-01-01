package core

import (
	"context"
	"reflect"
	"time"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/spend"
)

// SpendMeans says which ways out of a spend limit the command has that starts
// the agent. The zero value is run's.
type SpendMeans struct {
	// NoConsent is true of a command without --consent-over-budget.
	NoConsent bool
	// FetchesItself is true of one that fetches anew each time, so that a changed
	// limit holds from its next start.
	FetchesItself bool
	// OldCommits is true of one whose reviews start at commits of the past. They
	// keep the repository's limit of then, which no change reaches any more.
	OldCommits bool
}

// RunRequest is the run service invocation.
type RunRequest struct { //nolint:govet // field grouping documents the request surface
	ReadRequest
	SpendPlan         []spend.Phase
	SpendPolicy       *spend.Policy
	ConsentOverBudget bool
	LookPath          func(string) (string, error)
	PassThrough       []string
	Environ           []string
	Agent             string
	Recipe            string
	StageRaw          string
	BudgetRaw         string
	Checkout          string
	TimeoutRaw        string
	FindersRaw        string
	RoundsRaw         string
	// MaxCostUSD stops the run before a launch once its launches cost that
	// much, "" for no limit. An agent CLI with a limit of its own gets it too.
	MaxCostUSD   string
	ProbeTimeout time.Duration
	Print        bool
	Resume       bool
	// ReviewEmpty has the review of a change that leaves nothing to look at
	// written without an agent.
	ReviewEmpty            bool
	AllowShell             bool
	AllowAgentTooling      bool
	AllowAgentShell        bool
	AllowUnsandboxedReview bool
	UnsandboxedOptOut      bool
	RequireCoverage        bool
	JSONMode               bool
	Warnings               []string
	// Admit, when set, is called before every agent process the launch spawns,
	// and a refusal stops the launch before that spawn.
	Admit func(ctx context.Context, attempt int) *RefusalError `json:"-"`
	// Prices, when set, is the price table every spawn is measured with.
	Prices *agentcatalog.Prices `json:"-"`
	// MeasureSpend asks every launch to request the agent CLI's structured
	// cost output and measure each spawn's spend from it.
	MeasureSpend bool `json:"-"`
	// SpendReceipt has a run with one finder check the spend limits before its
	// agent starts and record what it cost, as a run with two finders always
	// does. The run verb sets it. A caller that admits every launch itself
	// (Admit) leaves it out.
	SpendReceipt bool `json:"-"`
	// SpendMeans is what a refusal over a spend limit may offer.
	SpendMeans SpendMeans `json:"-"`
	// SpendRepository is the repository whose month this run counts in, by its
	// [RepositoryName], for a bundle that lies outside of it. Empty means the one
	// the bundle lies in.
	SpendRepository string `json:"-"`
	// OnSpend, when set, receives each spawn's measured spend.
	OnSpend func(attempt int, usd, pricedBy string) `json:"-"`
	// OnUsageRejected, when set, is told that the agent CLI rejected the
	// structured-output flag.
	OnUsageRejected func() `json:"-"`
}

// RunResponse carries the run outcome: the envelope data, the warnings, the
// next step, and the launched process's wait code.
type RunResponse struct { //nolint:govet // field grouping documents the response surface
	Repo      string
	Pr        string
	At        string
	Data      *RunData
	Warnings  []string
	Next      string
	Exit      int
	Resumable bool
}

// RunData is the run verb's --json data profile.
type RunData struct { //nolint:govet // field order is the published property order
	Agent      string             `json:"agent"`
	Binary     string             `json:"binary"`
	Argv       []string           `json:"argv"`
	Bundle     string             `json:"bundle"`
	Artifact   string             `json:"artifact"`
	Recipe     *RecipePlan        `anyOf:"null"                 json:"recipe,omitempty"`
	Stage      *RecipeStageRender `anyOf:"null"                 json:"stage,omitempty"`
	StartedAt  string             `json:"started_at,omitempty"`
	EndedAt    string             `json:"ended_at,omitempty"`
	DurationMS int                `json:"duration_ms,omitempty"`
	Exit       int                `json:"exit"`
	TimedOut   bool               `json:"timed_out"`
	Timeout    int                `json:"timeout"`
	Fresh      bool               `json:"artifact_fresh"`
	Printed    bool               `json:"printed,omitempty"`
	Record     string             `json:"record,omitempty"`
	Execution  *RunExecution      `anyOf:"null"                 json:"execution,omitempty"`
	Resume     *RunResume         `anyOf:"null"                 json:"resume,omitempty"`
	Repair     *RunRepair         `anyOf:"null"                 json:"repair,omitempty"`
	Budget     *ReviewBudget      `anyOf:"null"                 json:"budget,omitempty"`
	Sandbox    *RunSandbox        `anyOf:"null"                 json:"sandbox,omitempty"`
}

// RunSandbox is the review launches' OS-sandbox posture.
type RunSandbox struct {
	Mechanism string   `enum:"sandbox-exec|bwrap|none"                          json:"mechanism"`
	Posture   string   `enum:"sandboxed|self-sandboxed|unsandboxed|unavailable" json:"posture"`
	Wrapper   []string `json:"wrapper,omitempty"`
}

// ReviewBudget is the resolved review-depth decision.
type ReviewBudget struct { //nolint:govet // field order is the published property order
	Tier         string   `enum:"light|standard|deep"      json:"tier"`
	Source       string   `enum:"flag|config"              json:"source"`
	Requested    string   `enum:"auto|light|standard|deep" json:"requested"`
	Files        int      `json:"files"`
	DiffBytes    int      `json:"diff_bytes"`
	Finders      int      `json:"finders"                  max:"2"                        min:"1"`
	CrossCheck   string   `enum:"off|opposite-finder"      json:"cross_check"`
	Reasons      []string `json:"reasons"`
	OverriddenBy string   `enum:"finders"                  json:"overridden_by,omitempty"`
}

// RunRepair is the repair-loop profile.
type RunRepair struct { //nolint:govet // field order is the published property order
	Rounds        int          `json:"rounds"`
	RoundsToValid int          `json:"rounds_to_valid"`
	FinalValid    bool         `json:"final_valid"`
	Attempts      []RunAttempt `json:"attempts"`
}

// RunAttempt is one launch-to-check round.
type RunAttempt struct { //nolint:govet // field order is the published property order
	Round        int          `json:"round"`
	PromptSHA256 string       `json:"prompt_sha256"`
	ReviewSHA256 string       `json:"review_sha256"`
	Evidence     *RunEvidence `anyOf:"null"         json:"evidence,omitempty"`
	Problems     []Problem    `json:"problems"`
	Truncated    int          `json:"truncated"`
	CheckOK      bool         `json:"check_ok"`
	WallS        float64      `json:"wall_s"`
}

// RunEvidence is one round's evidence verdict.
type RunEvidence struct {
	Settled      []string `json:"settled,omitempty"`
	QuoteGaps    int      `json:"quote_gaps"`
	ReceiptGaps  int      `json:"receipt_gaps"`
	SpecGaps     int      `json:"spec_gaps"`
	Errors       int      `json:"errors"`
	Insufficient bool     `json:"insufficient"`
}

// Wire renders the data object in wire order.
func (d *RunData) Wire() *jq.Obj {
	return structObj(reflect.ValueOf(d).Elem())
}

// RunExecution exposes the captured topology.
type RunExecution struct {
	ID       string            `json:"id"`
	Status   string            `enum:"in-progress|complete|partial" json:"status"`
	Counts   *FinderSummary    `anyOf:"null"                        json:"counts"`
	Failures []RunPhaseFailure `json:"failures"`
}

// RunResume is the --resume provenance.
type RunResume struct {
	ExecutionID string   `json:"execution_id"`
	PriorStatus string   `enum:"in-progress|complete|partial" json:"prior_status"`
	Fingerprint string   `json:"fingerprint"`
	PromptsHash string   `json:"prompts_hash"`
	Reused      []string `json:"reused"`
	Executed    []string `json:"executed"`
	Attempts    int      `json:"attempts"                     min:"1"`
}

// RunPhaseFailure identifies an incomplete phase.
type RunPhaseFailure struct {
	Phase string `json:"phase"`
	Code  string `json:"code"`
}
