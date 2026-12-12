package core

// Config is the typed repository configuration: the versioned
// `.verdict/config.json` shape.
type Config struct { //nolint:govet // field order is the published property order
	SchemaRef       string                   `json:"$schema,omitempty"          nonnull:"true"`
	SchemaVersion   string                   `const:"1"                         json:"schema_version"`
	Defaults        *ConfigDefaults          `json:"defaults,omitempty"         nonnull:"true"`
	Requirements    *ConfigRequirements      `json:"requirements,omitempty"     nonnull:"true"`
	Trigger         *ConfigTrigger           `json:"trigger,omitempty"          nonnull:"true"`
	Scopes          []ConfigScope            `json:"scopes,omitempty"`
	Profiles        map[string]ConfigProfile `json:"profiles,omitempty"`
	DefaultProfile  string                   `json:"default_profile,omitempty"  nonnull:"true"`
	SeverityWeights *ConfigSeverityWeights   `json:"severity_weights,omitempty" nonnull:"true"`
	Index           *ConfigIndex             `json:"index,omitempty"            nonnull:"true"`
	RigorPolicy     *ConfigRigorPolicy       `json:"rigor_policy,omitempty"     nonnull:"true"`
	Packs           *ConfigPacks             `json:"packs,omitempty"            nonnull:"true"`
	Tests           *ConfigTests             `json:"tests,omitempty"            nonnull:"true"`
	Verify          *ConfigVerify            `json:"verify,omitempty"           nonnull:"true"`
}

// ConfigPacks is the repository's built-in pack composition and optional org
// pack pin.
//
//nolint:govet // field order is the published property order
type ConfigPacks struct {
	MergeBuiltin  *bool          `json:"merge_builtin,omitempty"  nonnull:"true"`
	DisablePacks  []string       `json:"disable_packs,omitempty"  minItems:"1"   nonnull:"true"`
	DisableLenses []string       `json:"disable_lenses,omitempty" minItems:"1"   nonnull:"true"`
	DisableRules  []string       `json:"disable_rules,omitempty"  minItems:"1"   nonnull:"true"`
	OrgPack       *ConfigOrgPack `json:"org_pack,omitempty"       nonnull:"true"`
}

// ConfigOrgPack pins one central rules repository the whole organization
// shares. Ref is an immutable version: a 40-hex commit SHA or a semver tag.
type ConfigOrgPack struct {
	Repo string `json:"repo"`
	Ref  string `json:"ref"`
	Path string `json:"path,omitempty" nonnull:"true"`
}

// ConfigTests controls regression-test drafting.
type ConfigTests struct {
	Draft string `enum:"off|on-reproduce" json:"draft,omitempty"`
}

// ConfigVerify configures `verify`. Share lists gitignored dependency
// directories the command sees read-only inside its clean snapshot.
type ConfigVerify struct {
	Share []string `json:"share,omitempty" nonnull:"true"`
}

// ConfigRigorPolicy is the repository's publication floor: the mode and the
// rung each severity tier must reach before it posts.
type ConfigRigorPolicy struct {
	Mode          string `enum:"warn|gate"                          json:"mode,omitempty"`
	Critical      string `enum:"said|pointed|walked|ran|reproduced" json:"critical,omitempty"`
	Important     string `enum:"said|pointed|walked|ran|reproduced" json:"important,omitempty"`
	Informational string `enum:"said|pointed|walked|ran|reproduced" json:"informational,omitempty"`
}

// ConfigIndex holds the local code index caps; absent keys keep the built-in
// defaults.
type ConfigIndex struct {
	Files       *int   `json:"files,omitempty"         min:"1" nonnull:"true"`
	FileBytes   *int64 `json:"file_bytes,omitempty"    min:"1" nonnull:"true"`
	TreeBytes   *int64 `json:"tree_bytes,omitempty"    min:"1" nonnull:"true"`
	ShardsBytes *int64 `json:"shards_bytes,omitempty"  min:"1" nonnull:"true"`
	KeepTrees   *int   `json:"keep_trees,omitempty"    min:"1" nonnull:"true"`
	RefsPerFile *int   `json:"refs_per_file,omitempty" min:"1" nonnull:"true"`
}

// ConfigDefaults holds the ordinary review defaults.
type ConfigDefaults struct { //nolint:govet // field order is the published property order
	Finders *int `json:"finders,omitempty" max:"2" min:"1" nonnull:"true"`

	Budget *string `enum:"auto|light|standard|deep" json:"budget,omitempty" nonnull:"true"`

	SensitivePaths []string `json:"sensitive_paths,omitempty" minItems:"1" nonnull:"true"`

	Panel     []string `json:"panel,omitempty" minItems:"1"                nonnull:"true"`
	BudgetUSD *float64 `exclusiveMin:"0"       json:"budget_usd,omitempty" nonnull:"true"`

	MonthlyBudgetUSD   *float64        `exclusiveMin:"0"                        json:"monthly_budget_usd,omitempty"   nonnull:"true"`
	MaxBytes           *int64          `json:"max_bytes,omitempty"              min:"1"                               nonnull:"true"`
	Chunk              *bool           `json:"chunk,omitempty"                  nonnull:"true"`
	KBPolicy           *ConfigKBPolicy `json:"kb_policy,omitempty"              nonnull:"true"`
	Effort             *string         `enum:"cheap|standard|deep"              json:"effort,omitempty"               nonnull:"true"`
	DisplayMinSeverity *string         `enum:"critical|important|informational" json:"display_min_severity,omitempty" nonnull:"true"`
	PostMinSeverity    *string         `enum:"critical|important|informational" json:"post_min_severity,omitempty"    nonnull:"true"`

	SpecCoverageMin *int `json:"spec_coverage_min,omitempty" max:"100" min:"1" nonnull:"true"`
}

// ConfigKBPolicy carries the knowledge-base retirement quorum and ceiling.
type ConfigKBPolicy struct {
	MinJudged *int     `json:"min_judged,omitempty"  min:"1" nonnull:"true"`
	MaxFPRate *float64 `json:"max_fp_rate,omitempty" max:"1" min:"0"        nonnull:"true"`
	MaxChars  *int     `json:"max_chars,omitempty"   min:"1" nonnull:"true"`
}

// ConfigRequirements holds the conjunctive review requirements.
type ConfigRequirements struct { //nolint:govet // field order is the published property order
	BlockClauses  []BlockClause `json:"block_clauses,omitempty"                                minItems:"1"                    nonnull:"true"`                //nolint:revive // tags encode the published order and cannot wrap
	RequireChecks []string      `items_enum:"no-open-above-block|head-current|no-live-threads" json:"require_checks,omitempty" minItems:"1"   nonnull:"true"` //nolint:revive // tags encode exact enums and cannot wrap
	RequireBind   *bool         `json:"require_bind,omitempty"                                 nonnull:"true"`
}

// ConfigTrigger is the closed set of local trigger predicates.
type ConfigTrigger struct {
	Draft        *bool    `json:"draft,omitempty"         nonnull:"true"`
	TitleMatches string   `json:"title_matches,omitempty" nonnull:"true"`
	Authors      []string `json:"authors,omitempty"       minItems:"1"   nonnull:"true"`
	PathsInclude []string `json:"paths_include,omitempty" minItems:"1"   nonnull:"true"`
	PathsExclude []string `json:"paths_exclude,omitempty" minItems:"1"   nonnull:"true"`
	Labels       []string `json:"labels,omitempty"        minItems:"1"   nonnull:"true"`
	BaseBranches []string `json:"base_branches,omitempty" minItems:"1"   nonnull:"true"`
}

// BlockClause is one per-source, per-path blocking predicate.
type BlockClause struct {
	Name       string   `json:"name"`
	Threshold  string   `enum:"critical|important|informational"                                              json:"threshold"`                                          //nolint:revive // tags encode exact enums and cannot wrap
	Categories []string `items_enum:"logic|edge-case|security|performance|accidental-commit|style|docs|other" json:"categories,omitempty" minItems:"1"   nonnull:"true"` //nolint:revive // tags encode exact enums and cannot wrap
	Paths      []string `json:"paths,omitempty"                                                               minItems:"1"                nonnull:"true"`                //nolint:revive // tags encode the published order and cannot wrap
}

// ConfigScope is one path-scoped entry selected by include and exclude globs.
type ConfigScope struct { //nolint:govet // field order is the published property order
	Name         string              `json:"name"`
	Include      []string            `json:"include"                minItems:"1"   nonnull:"true"`
	Exclude      []string            `json:"exclude,omitempty"      nonnull:"true"`
	Profile      *string             `json:"profile,omitempty"      nonnull:"true"`
	Defaults     *ConfigDefaults     `json:"defaults,omitempty"     nonnull:"true"`
	Requirements *ConfigRequirements `json:"requirements,omitempty" nonnull:"true"`
}

// ConfigProfile is one named work-profile description.
type ConfigProfile struct { //nolint:govet // field order is the published property order
	Depth     *string  `enum:"standard|deep"                                          json:"depth,omitempty"  nonnull:"true"`
	Checks    []string `items_enum:"no-open-above-block|head-current|no-live-threads" json:"checks,omitempty" minItems:"1"   nonnull:"true"`
	MaxLenses *int     `json:"max_lenses,omitempty"                                   min:"0"                 nonnull:"true"`
}

// ConfigSeverityWeights overrides benchmark severity weights per field.
type ConfigSeverityWeights struct {
	Critical      *int `json:"critical,omitempty"      max:"1000000" min:"1" nonnull:"true"`
	Important     *int `json:"important,omitempty"     max:"1000000" min:"1" nonnull:"true"`
	Informational *int `json:"informational,omitempty" max:"1000000" min:"1" nonnull:"true"`
}

// SeverityWeights is the resolved, reproducible benchmark weighting policy.
type SeverityWeights struct {
	Critical      int `json:"critical"`
	Important     int `json:"important"`
	Informational int `json:"informational"`
}

// Weight returns a severity weight, defaulting to informational.
func (w SeverityWeights) Weight(severity string) int {
	switch severity {
	case "critical":
		return w.Critical
	case "important":
		return w.Important
	default:
		return w.Informational
	}
}
