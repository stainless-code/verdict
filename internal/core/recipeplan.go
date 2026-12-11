package core

// RecipePlan is the resolved review pipeline a run records: the published
// `data.recipe` object and the `recipe` key of `launcher.json`.
type RecipePlan struct { //nolint:govet // field order is the published data.recipe order
	Name      string        `json:"name"`
	Version   string        `json:"version"`
	Source    string        `enum:"builtin|repo" json:"source"`
	SHA256    string        `json:"sha256"`
	BudgetUSD float64       `exclusiveMin:"0"    json:"budget_usd,omitempty"`
	Stages    []RecipeStage `json:"stages"       maxItems:"4"                minItems:"4"`
	Warnings  []string      `json:"-"`
}

// RecipeStage is one resolved stage.
type RecipeStage struct { //nolint:govet // field order is the published stage order
	Kind       string       `enum:"lenses|synthesize|dedupe|rank" json:"kind"`
	LensSource string       `enum:"declared|bundle"               json:"lens_source,omitempty"`
	Lenses     []RecipeLens `json:"lenses,omitempty"`
	Model      string       `json:"model,omitempty"`
}

// RecipeStageRender names the one pipeline stage a `--print --stage <n>` render
// covers.
type RecipeStageRender struct { //nolint:govet // field order is the published data.stage order
	Index int    `json:"index"                         max:"4"     min:"1"`
	Kind  string `enum:"lenses|synthesize|dedupe|rank" json:"kind"`
}

// RecipeLens is one lens the lenses stage names.
type RecipeLens struct {
	ID          string `json:"id"`
	Model       string `json:"model,omitempty"`
	MaxFiles    int    `json:"max_files,omitempty"`
	MaxFindings int    `json:"max_findings,omitempty"`
}
