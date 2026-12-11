package core

import "github.com/stainless-code/verdict/internal/spend"

// CostRecord is one agent self-reported spend record read from a bundle's
// cost.json.
type CostRecord struct {
	ExecutionID   string        `json:"execution_id,omitempty"`
	Phases        []spend.Phase `json:"phases,omitempty"`
	SchemaVersion string        `const:"2"                     json:"schema_version,omitempty"`
	Effort        string        `json:"effort,omitempty"`
	Models        []ModelSpend  `json:"models,omitempty"`
	EstUSD        *float64      `json:"est_usd,omitempty"`
	WallSeconds   *float64      `json:"wall_seconds,omitempty"`
	DiffBytes     *float64      `json:"diff_bytes,omitempty"`
	Lenses        []LensUsage   `json:"lenses,omitempty"`

	Run          string      `json:"run,omitempty"`
	InputsSHA256 string      `json:"inputs_sha256,omitempty"`
	GroupCosts   []GroupCost `json:"group_costs,omitempty"`
}

// GroupCost is one group's agent-reported spend inside a cost record.
type GroupCost struct {
	EstUSD *float64 `json:"est_usd,omitempty"`
	Group  string   `json:"group"`
	Effort string   `json:"effort"`
}

// LensUsage is one agent-reported group entry and the labels dispatched for
// it.
type LensUsage struct {
	Group  string   `json:"group"`
	Labels []string `json:"labels"`
}

// ModelSpend is one model's token record inside a cost record.
type ModelSpend struct { //nolint:govet // field order is the published property order
	Name                     string   `json:"name"`
	InputTokens              float64  `json:"input_tokens,omitempty"`
	OutputTokens             float64  `json:"output_tokens,omitempty"`
	CacheReadInputTokens     *float64 `json:"cache_read_input_tokens,omitempty"`
	CacheCreationInputTokens *float64 `json:"cache_creation_input_tokens,omitempty"`
}
