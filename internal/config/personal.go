package config

import (
	"errors"
	"fmt"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/spend"
)

// SettingsPath returns the operator settings file path from HOME and
// XDG_CONFIG_HOME: the one spelling the prefs layer and the pack reader use.
// It is "" when neither is absolute: a relative one would resolve where
// verdict runs, and a checkout's own file would read as the operator's.
func SettingsPath(home, xdg string) string {
	base := xdg
	if !filepath.IsAbs(base) {
		if !filepath.IsAbs(home) {
			return ""
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "verdict", "settings.json")
}

// Personal settings keep the existing file path (the operator settings
// file) and gain four optional sections: review, spend, privacy, and the
// explicit org pack list. This foundation slice models and parses those
// sections and wires them into the resolver; the CLI prefs layer keeps its
// existing behavior and adopts these sections in a later consumer slice.

// PersonalSpend holds the operator authorization limit and the strictness
// guards, plus the price table a token-only agent CLI is measured against.
// The repository can never raise the personal limit: spend is a constraint,
// never a default.
type PersonalSpend struct {
	// Prices are the model prices the operator set, keyed by model. Verdict
	// ships no prices: an agent CLI that reports its cost needs none, and one
	// that reports only token usage is priced only from here.
	Prices               map[string]agentcatalog.PriceOverride
	BudgetUSD            *float64
	MonthlyBudgetUSD     *float64
	RequireKnownEstimate bool
	EnforceCap           bool
}

// PersonalPrivacy holds the exclusion globs fetch enforces before any
// model-facing export is produced. Repository scopes and flags can never
// narrow, remove, or except these exclusions.
type PersonalPrivacy struct {
	Exclusions []string
}

// PersonalSandbox is the operator's sandbox allowance, and each entry is a
// trust decision, not a preference: anything listening on a listed loopback
// port, and any account behind a listed host, is reachable by the agent.
type PersonalSandbox struct {
	// LoopbackPorts are the local services a launch may reach — a local model
	// server, typically.
	LoopbackPorts []int
	// EgressHosts are the extra `host:port` destinations a Linux launch may
	// reach beyond its agent's own provider hosts. A macOS launch's network is
	// open, so they change nothing there.
	EgressHosts []string
	// ReviewUnixSockets and VerifyUnixSockets let a Linux review launch, or a
	// `verify --sandbox` command, make unix sockets, and so connect to any in
	// its view.
	ReviewUnixSockets bool
	VerifyUnixSockets bool
}

// PersonalAgent is one operator-defined run agent from the prefs file. It has
// the same launch fields as a shipped row; Source is set by the run service,
// never by the document.
type PersonalAgent struct {
	Name       string
	Binary     string
	PromptFlag string
	ModelFlag  string
	Install    string
	ProbeMatch string
	// Shell is "none" when you declare that the agent, as you launch it, gives
	// its model no shell. Without it a review of the agent needs
	// --allow-agent-shell.
	Shell     string
	Args      []string
	ProbeArgs []string
	// StatePaths are the agent's own state paths, relative to HOME, which a
	// review launch in verdict's OS sandbox may write: the same shape as a
	// shipped row's (a trailing `*` names a prefix).
	StatePaths []string
	// EgressHosts are the agent's provider hosts as `host:port`. Declaring
	// them states that its client honors the proxy variables, without which
	// a Linux review launch of it refuses.
	EgressHosts []string
}

// PersonalSettings is the parsed personal layer: review defaults (every
// defaults key except budget_usd, which lives in spend), the spend
// constraint, the privacy constraint, the review sandbox allowance, the
// explicit org pack paths, the operator-defined run agents, and the extension
// allowlist.
//
//nolint:govet // the sections read in resolver order
type PersonalSettings struct {
	Review  Partial
	Spend   PersonalSpend
	Privacy PersonalPrivacy
	Sandbox PersonalSandbox
	Packs   []string
	Agents  []PersonalAgent
	// Extensions is the allowlist of external programs, in name order.
	Extensions []PersonalExtension
}

// spendPath addresses the personal spend constraint section.
const spendPath = "$.spend"

// packsPath addresses the explicit org pack list: directories, never a scan.
const packsPath = "$.packs"

// agentsPath addresses the operator-defined run agents: prefs only.
const (
	agentsPath = "$.agents"
	pathDot    = "."
)

// sandboxPath addresses the review sandbox allowance section.
const sandboxPath = "$.sandbox"

// loopbackPortsPath and the others address the sandbox allowance's members.
const (
	loopbackPortsPath = sandboxPath + pathDot + "loopback_ports"
	egressHostsPath   = sandboxPath + pathDot + "egress_hosts"
	reviewSocketsKey  = "review_unix_sockets"
	verifySocketsKey  = "verify_unix_sockets"
)

// Loopback port bounds: a JSON integer inside the TCP port range, and a cap on
// how many the allowance may list. Each port renders about 60 bytes into the
// review profile, so an unbounded list could hand sandbox-exec a profile of
// megabytes to compile: the cap keeps a refusal legible instead.
const (
	minLoopbackPort  = 1
	maxLoopbackPort  = 65535
	maxLoopbackPorts = 64
)

// Shared diagnostics for the closed agents shape.
const (
	wantObjectMsg = "want an object, got %s"
	binaryField   = ".binary"
)

// agentNamePattern is the published name vocabulary: a lowercase slug that
// starts with an alphanumeric byte.
var agentNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// ParsePersonal reads the personal sections in the same fixed order as
// the repository parser: size, JSON shape, credential scan, unknown
// fields, then semantic validation. A budget_usd inside review refuses as
// misplaced: it belongs under spend.
func ParsePersonal(raw []byte) (*PersonalSettings, *core.RefusalError) {
	if len(raw) > MaxConfigBytes {
		return nil, refuse(CodeTooLarge, "personal settings are %d bytes, over the %d-byte cap", len(raw), MaxConfigBytes)
	}
	doc, ref := decodeStrict(raw)
	if ref != nil {
		return nil, ref
	}
	root, ok := doc.(map[string]any)
	if !ok {
		return nil, refuse(CodeBadConfig, "$: want a JSON object, got %s", jsonKind(doc))
	}
	if ref := credentialScanPersonal(root); ref != nil {
		return nil, ref
	}
	if ref := checkPersonalUnknown(root); ref != nil {
		return nil, ref
	}
	return buildPersonal(root)
}

// checkPersonalUnknown refuses unknown fixed-shape keys and a non-string
// $schema. It runs after the credential scan, matching the repository
// parser's fixed order.
func checkPersonalUnknown(root map[string]any) *core.RefusalError {
	if raw, ok := root["$schema"]; ok {
		if _, isStr := raw.(string); !isStr {
			return refuse(CodeBadConfig, "$schema: want a string, got %s", jsonKind(raw))
		}
	}
	if ref := checkKeys("$", root, personalTopFields); ref != nil {
		return ref
	}
	return checkPersonalSections(root)
}

// checkPersonalSections walks the typed personal sections when present. The
// review section carries the same defaults shape as the repository layer, so it
// gets the same recursive walk: checking only its top level let a misspelled
// kb_policy member keep the built-in threshold while the identical typo in
// .verdict/config.json refused typed.
func checkPersonalSections(root map[string]any) *core.RefusalError {
	if ref := checkPresent(root, personalSectionReview, func(raw any) *core.RefusalError {
		return checkDefaultsKeys(raw, "$."+personalSectionReview)
	}); ref != nil {
		return ref
	}
	for _, section := range []struct {
		key    string
		fields []string
	}{
		{personalSectionSpend, personalSpendFields},
		{personalSectionPrivacy, personalPrivacyFields},
		{personalSectionSandbox, personalSandboxFields},
	} {
		if ref := checkPresent(root, section.key, flatKeys("$."+section.key, section.fields)); ref != nil {
			return ref
		}
	}
	if ref := checkPresent(root, personalSectionSpend, checkPriceRowKeys); ref != nil {
		return ref
	}
	if ref := checkPresent(root, personalSectionAgents, checkAgentKeys); ref != nil {
		return ref
	}
	return checkPresent(root, personalSectionExtensions, checkExtensionKeys)
}

// checkPriceRowKeys refuses an unknown key inside one operator price row: a
// misspelled `cached_input` would otherwise price every cached token at the
// full input rate.
func checkPriceRowKeys(raw any) *core.RefusalError {
	spendObj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	prices, ok := spendObj["prices"].(map[string]any)
	if !ok {
		return nil
	}
	for _, model := range sortedObjectKeys(prices) {
		row, ok := prices[model].(map[string]any)
		if !ok {
			continue
		}
		if ref := checkKeys("$.spend.prices."+model, row, personalPriceFields); ref != nil {
			return ref
		}
	}
	return nil
}

// checkAgentKeys refuses unknown keys and wrong shapes inside the agents
// section before the semantic pass reads any field.
func checkAgentKeys(raw any) *core.RefusalError {
	obj, ok := raw.(map[string]any)
	if !ok {
		return agentRefuse(agentsPath, wantObjectMsg, jsonKind(raw))
	}
	for _, name := range sortedObjectKeys(obj) {
		value := obj[name]
		path := agentsPath + pathDot + name
		entry, ok := value.(map[string]any)
		if !ok {
			return agentRefuse(path, wantObjectMsg, jsonKind(value))
		}
		if ref := checkKeys(path, entry, personalAgentFields); ref != nil {
			return refuse(CodeBadSettings, "%s", ref.Message)
		}
	}
	return nil
}

// agentRefuse keeps every agents-section diagnostic in the settings refusal
// family, with the JSON path the operator has to edit.
func agentRefuse(path, format string, args ...any) *core.RefusalError {
	return refuse(CodeBadSettings, "%s: %s", path, fmt.Sprintf(format, args...))
}

// checkPresent runs one section check when the key is present; absent reads
// clean and the semantic pass names anything else.
func checkPresent(root map[string]any, key string, check func(any) *core.RefusalError) *core.RefusalError {
	raw, ok := root[key]
	if !ok {
		return nil
	}
	return check(raw)
}

// flatKeys refuses unknown keys at one level, deferring shape errors to the
// semantic pass.
func flatKeys(path string, fields []string) func(any) *core.RefusalError {
	return func(raw any) *core.RefusalError {
		obj, isObj := raw.(map[string]any)
		if !isObj {
			return nil
		}
		return checkKeys(path, obj, fields)
	}
}

// buildPersonal validates the three sections and constructs the typed
// personal layer.
func buildPersonal(root map[string]any) (*PersonalSettings, *core.RefusalError) {
	out := &PersonalSettings{}
	builders := []struct {
		build func(raw any) *core.RefusalError
		key   string
	}{
		{key: personalSectionReview, build: func(raw any) *core.RefusalError {
			val, ref := buildPersonalReview(raw)
			return assignSection(&out.Review, val, ref)
		}},
		{key: personalSectionSpend, build: func(raw any) *core.RefusalError {
			val, ref := buildPersonalSpend(raw)
			return assignSection(&out.Spend, val, ref)
		}},
		{key: personalSectionPrivacy, build: func(raw any) *core.RefusalError {
			val, ref := buildPersonalPrivacy(raw)
			return assignSection(&out.Privacy, val, ref)
		}},
		{key: personalSectionPacks, build: func(raw any) *core.RefusalError {
			val, ref := buildPersonalPacks(raw)
			return assignSection(&out.Packs, val, ref)
		}},
		{key: personalSectionAgents, build: func(raw any) *core.RefusalError {
			val, ref := buildPersonalAgents(raw)
			return assignSection(&out.Agents, val, ref)
		}},
		{key: personalSectionSandbox, build: func(raw any) *core.RefusalError {
			val, ref := buildPersonalSandbox(raw)
			return assignSection(&out.Sandbox, val, ref)
		}},
		{key: personalSectionExtensions, build: func(raw any) *core.RefusalError {
			val, ref := buildPersonalExtensions(raw)
			return assignSection(&out.Extensions, val, ref)
		}},
	}
	// The section order is fixed: it decides which refusal a document
	// with several violations reports first.
	for _, b := range builders {
		raw, ok := root[b.key]
		if !ok {
			continue
		}
		if ref := b.build(raw); ref != nil {
			return nil, ref
		}
	}
	return out, nil
}

// assignSection stores one successfully parsed personal section and
// forwards its refusal: a refused section contributes nothing.
func assignSection[T any](dst *T, val T, ref *core.RefusalError) *core.RefusalError {
	if ref != nil {
		return ref
	}
	*dst = val
	return nil
}

// buildPersonalReview validates the personal review defaults: every
// defaults key except budget_usd, which refuses here as misplaced.
// Absent reads as no personal review layer.
func buildPersonalReview(raw any) (Partial, *core.RefusalError) {
	var zero Partial
	obj, ref := asObject(raw, "$.review")
	if ref != nil {
		return zero, ref
	}
	if _, misplaced := obj["budget_usd"]; misplaced {
		return zero, refuse(CodeBadConfig, "$.review.budget_usd: misplaced, the authorization limit lives under spend")
	}
	defaults, ref := buildDefaults(raw, "$.review")
	if ref != nil {
		return zero, ref
	}
	if defaults == nil {
		return zero, nil
	}
	return partialFromDefaults(defaults), nil
}

// buildPersonalSpend validates the spend constraint section. Absent
// reads as no spend constraint.
func buildPersonalSpend(raw any) (PersonalSpend, *core.RefusalError) {
	var zero PersonalSpend
	obj, ref := asObject(raw, spendPath)
	if ref != nil {
		return zero, ref
	}
	out := PersonalSpend{}
	var err *core.RefusalError
	if out.BudgetUSD, err = presentValue(obj, "budget_usd", spendPath, positiveFloat); err != nil {
		return zero, err
	}
	if out.MonthlyBudgetUSD, err = presentValue(obj, "monthly_budget_usd", spendPath, positiveFloat); err != nil {
		return zero, err
	}
	if out.RequireKnownEstimate, err = presentBool(obj, "require_known_estimate", spendPath); err != nil {
		return zero, err
	}
	if out.EnforceCap, err = presentBool(obj, "enforce_cap", spendPath); err != nil {
		return zero, err
	}
	if out.Prices, err = buildPrices(obj, spendPath); err != nil {
		return zero, err
	}
	return out, nil
}

// pricesKey is the spend section's price table: the operator's per-model
// rates, the only prices a token-only agent CLI is measured against.
const pricesKey = "prices"

// buildPrices reads the operator's price table. Absent reads as no price at
// all, which prices nothing rather than everything.
func buildPrices(obj map[string]any, path string) (map[string]agentcatalog.PriceOverride, *core.RefusalError) {
	raw, ok := obj[pricesKey]
	if !ok {
		return nil, nil
	}
	pricePath := path + pathDot + pricesKey
	entries, ref := asObject(raw, pricePath)
	if ref != nil {
		return nil, ref
	}
	out := make(map[string]agentcatalog.PriceOverride, len(entries))
	for _, model := range sortedObjectKeys(entries) {
		if why := agentcatalog.ModelNameShape(model); why != "" {
			return nil, refuse(CodeBadConfig, "%s: model %q %s", pricePath, model, why)
		}
		row, ref := buildPriceRow(entries[model], pricePath+pathDot+model)
		if ref != nil {
			return nil, ref
		}
		out[model] = row
	}
	return out, nil
}

// buildPriceRow validates one model's three rates: USD per million tokens,
// parsed the way every other amount is, with a zero rate only where a free
// tier exists (cached input).
func buildPriceRow(raw any, path string) (agentcatalog.PriceOverride, *core.RefusalError) {
	var zero agentcatalog.PriceOverride
	obj, ref := asObject(raw, path)
	if ref != nil {
		return zero, ref
	}
	input, inputRat, ref := priceRate(obj, "input", path)
	if ref != nil {
		return zero, ref
	}
	cached, cachedRat, ref := priceRate(obj, "cached_input", path)
	if ref != nil {
		return zero, ref
	}
	output, outputRat, ref := priceRate(obj, "output", path)
	if ref != nil {
		return zero, ref
	}
	if inputRat.Sign() == 0 {
		return zero, refuse(CodeBadConfig, "%s.input: want a rate above 0 (USD per million input tokens)", path)
	}
	if outputRat.Sign() == 0 {
		return zero, refuse(CodeBadConfig, "%s.output: want a rate above 0 (USD per million output tokens)", path)
	}
	if cachedRat.Cmp(inputRat) > 0 {
		return zero, refuse(CodeBadConfig, "%s.cached_input: want a rate no higher than input's %s, got %s",
			path, input, cached)
	}
	return agentcatalog.PriceOverride{InputUSD: input, CachedInputUSD: cached, OutputUSD: output}, nil
}

// priceRate reads one required rate as a nonnegative decimal literal, in the
// canonical form the price arithmetic parses. presentValue names a missing
// key as a wrong type, so the pair is checked before it is read.
func priceRate(obj map[string]any, key, path string) (string, *big.Rat, *core.RefusalError) {
	if _, ok := obj[key]; !ok {
		return "", nil, refuse(CodeBadConfig, "%s: %s is required (USD per million tokens)", path, key)
	}
	num, ref := toNumber(obj[key], path+pathDot+key, "a nonnegative number")
	if ref != nil {
		return "", nil, ref
	}
	rat, ok := spend.ParseAmount(num.literal)
	if !ok {
		return "", nil, refuse(CodeBadConfig, "%s: %q is not a bounded nonnegative amount", path+pathDot+key, num.literal)
	}
	return spend.FormatRat(rat), rat, nil
}

// presentBool reads one optional boolean key: absent reads false.
func presentBool(obj map[string]any, key, path string) (bool, *core.RefusalError) {
	val, ref := presentValue(obj, key, path, asBool)
	if ref != nil || val == nil {
		return false, ref
	}
	return *val, nil
}

// BuiltinAgentNames lists the names a prefs-defined agent may not shadow.
// The run table is the authority; a test in that package keeps this list equal
// to it, so a new shipped row cannot become a silently shadowed operator name.
func BuiltinAgentNames() []string {
	return []string{
		"adal", "agy", "amp", "auggie", "autohand", "bob", "claude",
		"cline", "codearts", "codebuddy", "codex", "commandcode", "continue",
		"copilot", "cortex", "crush", "cursor", "dcode", "devin", "dexto",
		"droid", "forge", "fx", "gemini", "goose", "grok", "hermes", "jazz",
		"junie", "kilo", "kimchi", "kimi", "kiro", "kode", "mcode",
		"neovate", "openclaw", "opencode", "pa", "pi", "qoder", "qodercn",
		"qwen", "rovodev", "vibe", "zcode",
	}
}

// buildPersonalAgents validates the closed operator-agent shape. Names are
// read in sorted order so one malformed document always yields the same first
// diagnostic. Every failure names the agents key and the offending field.
func buildPersonalAgents(raw any) ([]PersonalAgent, *core.RefusalError) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, agentRefuse(agentsPath, wantObjectMsg, jsonKind(raw))
	}
	builtins := BuiltinAgentNames()
	out := make([]PersonalAgent, 0, len(obj))
	for _, name := range slices.Sorted(maps.Keys(obj)) {
		row, ref := buildAgentRow(name, obj[name], builtins)
		if ref != nil {
			return nil, ref
		}
		out = append(out, row)
	}
	return out, nil
}

// buildAgentRow validates one named row and fills its defaults.
func buildAgentRow(name string, raw any, builtins []string) (PersonalAgent, *core.RefusalError) {
	path := agentsPath + pathDot + name
	if !agentNamePattern.MatchString(name) {
		return PersonalAgent{}, agentRefuse(path, "want a name matching [a-z0-9][a-z0-9-]*")
	}
	if slices.Contains(builtins, name) {
		return PersonalAgent{}, agentRefuse(path, "collides with a built-in agent; pick another name")
	}
	entry, ok := raw.(map[string]any)
	if !ok {
		return PersonalAgent{}, agentRefuse(path, wantObjectMsg, jsonKind(raw))
	}
	binary, ref := agentBinary(entry, path)
	if ref != nil {
		return PersonalAgent{}, ref
	}
	args, ref := agentArgs(entry, path)
	if ref != nil {
		return PersonalAgent{}, ref
	}
	prompt, model, install, ref := agentOptionalFields(entry, path)
	if ref != nil {
		return PersonalAgent{}, ref
	}
	row := PersonalAgent{
		Name: name, Binary: binary, Args: args, PromptFlag: prompt,
		ModelFlag: model, Install: install,
	}
	// A separate statement: the order in which a return list evaluates `row`
	// against the call that fills it is unspecified.
	ref = agentLaunchFields(entry, path, &row)
	return row, ref
}

// agentLaunchFields reads the optional identity probe, state paths, and
// egress hosts into row.
func agentLaunchFields(entry map[string]any, path string, row *PersonalAgent) *core.RefusalError {
	var ref *core.RefusalError
	if row.ProbeArgs, row.ProbeMatch, ref = agentProbeFields(entry, path); ref != nil {
		return ref
	}
	if row.StatePaths, ref = agentStatePaths(entry, path); ref != nil {
		return ref
	}
	if row.Shell, ref = agentShell(entry, path); ref != nil {
		return ref
	}
	row.EgressHosts, ref = agentEgressHosts(entry, path)
	return ref
}

// agentShell reads the optional shell declaration. "none" is the only claim
// there is to make: anything else is what an absent key already says.
func agentShell(entry map[string]any, path string) (string, *core.RefusalError) {
	if _, ok := entry["shell"]; !ok {
		return "", nil
	}
	shell, ref := agentOptionalString(entry, "shell", path)
	if ref != nil {
		return "", ref
	}
	if shell != agentcatalog.ShellNone {
		return "", agentRefuse(path+".shell", "%q is not %q, the one posture an agent can declare",
			shell, agentcatalog.ShellNone)
	}
	return shell, nil
}

// agentEgressHosts reads the optional provider host list.
func agentEgressHosts(entry map[string]any, path string) ([]string, *core.RefusalError) {
	hosts, ref := agentStringArray(entry, "egress_hosts", path)
	if ref != nil {
		return nil, ref
	}
	if len(hosts) > agentcatalog.MaxEgressHosts {
		return nil, agentRefuse(path+".egress_hosts", "%d entries, over the cap of %d", len(hosts),
			agentcatalog.MaxEgressHosts)
	}
	for i, entry := range hosts {
		address, why := agentcatalog.EgressHost(entry)
		if why != "" {
			return nil, agentRefuse(arrayPath(path+".egress_hosts", i), "%q %s", entry, why)
		}
		hosts[i] = address
	}
	return hosts, nil
}

func agentOptionalFields(entry map[string]any, path string) (prompt, model, install string, ref *core.RefusalError) {
	if prompt, ref = agentOptionalString(entry, "prompt_flag", path); ref != nil {
		return "", "", "", ref
	}
	if model, ref = agentOptionalString(entry, "model_flag", path); ref != nil {
		return "", "", "", ref
	}
	install, ref = agentOptionalString(entry, "install", path)
	return prompt, model, install, ref
}

// agentStatePaths reads the optional state path list: each a clean path
// below HOME in slash form, optionally ending in `*`.
func agentStatePaths(entry map[string]any, path string) ([]string, *core.RefusalError) {
	paths, ref := agentStringArray(entry, "state_locations", path)
	if ref != nil {
		return nil, ref
	}
	for i, rel := range paths {
		if why := agentcatalog.StatePathShape(strings.TrimSuffix(rel, "*")); why != "" {
			return nil, agentRefuse(arrayPath(path+".state_locations", i), "%q %s", rel, why)
		}
	}
	return paths, nil
}

// agentBinary requires a non-blank name on PATH or an absolute path, so a
// prefs file cannot name a relative executable the agent might resolve inside
// a reviewed repository.
func agentBinary(entry map[string]any, path string) (string, *core.RefusalError) {
	raw, ok := entry["binary"]
	if !ok {
		return "", agentRefuse(path+binaryField, "is required")
	}
	binary, ok := raw.(string)
	if !ok {
		return "", agentRefuse(path+binaryField, "want a string, got %s", jsonKind(raw))
	}
	if strings.TrimSpace(binary) == "" {
		return "", agentRefuse(path+binaryField, "want a non-blank string")
	}
	if strings.ContainsAny(binary, `/\`) && !filepath.IsAbs(binary) {
		return "", agentRefuse(path+binaryField, "must be absolute when it names a path")
	}
	return binary, nil
}

// agentArgs reads the optional argument list, defaulting to an empty one.
func agentArgs(entry map[string]any, path string) ([]string, *core.RefusalError) {
	return agentStringArray(entry, "args", path)
}

// agentProbeFields reads the optional identity check. A probe without a match
// cannot identify anything, so the pair is validated at the prefs boundary.
func agentProbeFields(entry map[string]any, path string) (args []string, match string, ref *core.RefusalError) {
	_, present := entry["probe_args"]
	if present {
		args, ref = agentProbeArgs(entry, path)
		if ref != nil {
			return nil, "", ref
		}
	}
	match, ref = agentOptionalString(entry, "probe_match", path)
	if ref != nil {
		return nil, "", ref
	}
	if present && match == "" {
		return nil, "", agentRefuse(path+".probe_match", "is required when probe_args is set")
	}
	return args, match, nil
}

// agentProbeArgs reads a configured probe's argument list; a present but
// empty list would silently disable the identity check at launch.
func agentProbeArgs(entry map[string]any, path string) ([]string, *core.RefusalError) {
	args, ref := agentStringArray(entry, "probe_args", path)
	if ref != nil {
		return nil, ref
	}
	if len(args) == 0 {
		return nil, agentRefuse(path+".probe_args", "want at least one argument")
	}
	return args, nil
}

// agentStringArray reads one optional array of strings, defaulting to empty.
func agentStringArray(entry map[string]any, key, path string) ([]string, *core.RefusalError) {
	raw, ok := entry[key]
	if !ok {
		return []string{}, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, agentRefuse(path+"."+key, "want an array of strings, got %s", jsonKind(raw))
	}
	out := make([]string, 0, len(items))
	for i, item := range items {
		arg, ok := item.(string)
		if !ok {
			return nil, agentRefuse(arrayPath(path+"."+key, i), "want a string, got %s", jsonKind(item))
		}
		out = append(out, arg)
	}
	return out, nil
}

// agentOptionalString reads one optional string field, defaulting to empty.
func agentOptionalString(entry map[string]any, key, path string) (string, *core.RefusalError) {
	raw, ok := entry[key]
	if !ok {
		return "", nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", agentRefuse(path+"."+key, "want a string, got %s", jsonKind(raw))
	}
	return value, nil
}

// buildPersonalPacks validates the explicit org pack directory list. An
// absent key reads as no org layer; there is no directory scan.
func buildPersonalPacks(raw any) ([]string, *core.RefusalError) {
	items, ref := asArray(raw, packsPath)
	if ref != nil {
		return nil, ref
	}
	out := make([]string, 0, len(items))
	for i, item := range items {
		path, ref := nonEmptyString(item, arrayPath(packsPath, i))
		if ref != nil {
			return nil, ref
		}
		out = append(out, path)
	}
	return out, nil
}

// buildPersonalPrivacy validates the privacy exclusion globs. Absent
// reads as no exclusions.
func buildPersonalPrivacy(raw any) (PersonalPrivacy, *core.RefusalError) {
	var zero PersonalPrivacy
	obj, ref := asObject(raw, "$.privacy")
	if ref != nil {
		return zero, ref
	}
	raw, ok := obj["exclusions"]
	if !ok {
		return PersonalPrivacy{}, nil
	}
	exclusions, ref := globArray(raw, "$.privacy.exclusions", 1)
	if ref != nil {
		return zero, ref
	}
	return PersonalPrivacy{Exclusions: exclusions}, nil
}

// buildPersonalSandbox validates the sandbox allowance. Absent reads as no
// allowance. A document that names anything but a port — a string, a
// fraction, a value outside 1-65535 — refuses rather than reviewing with a
// list the operator did not write, so a typo narrows the allowance, never
// widens it. A repeated port renders one more allow for the same port, which
// adds nothing.
func buildPersonalSandbox(raw any) (PersonalSandbox, *core.RefusalError) {
	var zero, out PersonalSandbox
	obj, ref := asObject(raw, sandboxPath)
	if ref != nil {
		return zero, settingsRefusal(ref)
	}
	if ref := buildSocketAllowances(obj, &out); ref != nil {
		return zero, ref
	}
	if ref := buildNetworkAllowances(obj, &out); ref != nil {
		return zero, ref
	}
	return out, nil
}

// buildSocketAllowances reads the two unix socket booleans into out.
func buildSocketAllowances(obj map[string]any, out *PersonalSandbox) *core.RefusalError {
	for _, allowance := range []struct {
		to  *bool
		key string
	}{{&out.ReviewUnixSockets, reviewSocketsKey}, {&out.VerifyUnixSockets, verifySocketsKey}} {
		raw, ok := obj[allowance.key]
		if !ok {
			continue
		}
		value, ref := asBool(raw, sandboxPath+pathDot+allowance.key)
		if ref != nil {
			return settingsRefusal(ref)
		}
		*allowance.to = value
	}
	return nil
}

// buildNetworkAllowances reads the host and port lists into out.
func buildNetworkAllowances(obj map[string]any, out *PersonalSandbox) *core.RefusalError {
	var ref *core.RefusalError
	if rawHosts, ok := obj["egress_hosts"]; ok {
		if out.EgressHosts, ref = buildEgressHosts(rawHosts); ref != nil {
			return ref
		}
	}
	if rawPorts, ok := obj["loopback_ports"]; ok {
		if out.LoopbackPorts, ref = buildLoopbackPorts(rawPorts); ref != nil {
			return ref
		}
	}
	return nil
}

// buildLoopbackPorts validates the port list.
func buildLoopbackPorts(raw any) ([]int, *core.RefusalError) {
	items, ref := asArray(raw, loopbackPortsPath)
	if ref != nil {
		return nil, settingsRefusal(ref)
	}
	if len(items) > maxLoopbackPorts {
		return nil, refuse(CodeBadSettings, "%s: %d entries, over the cap of %d",
			loopbackPortsPath, len(items), maxLoopbackPorts)
	}
	ports := make([]int, 0, len(items))
	for i, item := range items {
		port, ref := boundedIntRange(item, arrayPath(loopbackPortsPath, i), minLoopbackPort, maxLoopbackPort)
		if ref != nil {
			return nil, settingsRefusal(ref)
		}
		ports = append(ports, port)
	}
	return ports, nil
}

// buildEgressHosts validates the extra destinations, failing closed as the
// port list does.
func buildEgressHosts(raw any) ([]string, *core.RefusalError) {
	items, ref := asArray(raw, egressHostsPath)
	if ref != nil {
		return nil, settingsRefusal(ref)
	}
	if len(items) > agentcatalog.MaxEgressHosts {
		return nil, refuse(CodeBadSettings, "%s: %d entries, over the cap of %d",
			egressHostsPath, len(items), agentcatalog.MaxEgressHosts)
	}
	out := make([]string, 0, len(items))
	for i, item := range items {
		path := arrayPath(egressHostsPath, i)
		entry, ok := item.(string)
		if !ok {
			return nil, refuse(CodeBadSettings, "%s: want a string, got %s", path, jsonKind(item))
		}
		address, why := agentcatalog.EgressHost(entry)
		if why != "" {
			return nil, refuse(CodeBadSettings, "%s: %q %s", path, entry, why)
		}
		out = append(out, address)
	}
	return out, nil
}

// settingsRefusal keeps one diagnostic in the settings refusal family with the
// JSON path the operator has to edit.
func settingsRefusal(ref *core.RefusalError) *core.RefusalError {
	if ref == nil {
		return nil
	}
	return refuse(CodeBadSettings, "%s", ref.Message)
}

// LoadPersonal reads the operator settings file at path without creating
// it: absent reads as no personal layer. Parse refusals pass through.
func LoadPersonal(path string) (*PersonalSettings, *core.RefusalError) {
	if path == "" {
		return &PersonalSettings{}, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && !linksNowhere(path) {
		return &PersonalSettings{}, nil
	}
	if err != nil {
		return nil, refuse(CodeBadConfig, "could not read personal settings at %s", path)
	}
	settings, ref := ParsePersonal(raw)
	return settings, namedRefusal("settings file "+path, ref)
}

// linksNowhere reports a settings file, or its directory, that is a link to
// nothing. The spend ceilings live there, so it is a broken file to refuse,
// never an operator who set none.
func linksNowhere(path string) bool {
	for _, at := range []string{path, filepath.Dir(path)} {
		info, err := os.Lstat(at)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			if _, err := os.Stat(at); err != nil {
				return true
			}
		}
	}
	return false
}

// personalSections are the settings sections this parser owns.
var personalSections = []string{
	personalSectionReview, personalSectionSpend, personalSectionPrivacy,
	personalSectionPacks, personalSectionAgents, personalSectionSandbox,
	personalSectionExtensions,
}

// ValidatePersonalSections checks the typed personal sections of an
// already-decoded settings document: unknown fields inside them, a
// misplaced budget_usd, and semantic violations refuse with the typed
// configuration codes. Presentation sections and unknown top-level
// sections are the caller's concern. The parse owns the contract so the
// settings loader and the fetch-time personal read can never disagree.
func ValidatePersonalSections(doc map[string]any) *core.RefusalError {
	root := make(map[string]any, len(personalSections))
	for _, key := range personalSections {
		if raw, ok := doc[key]; ok {
			root[key] = raw
		}
	}
	if ref := checkPersonalSections(root); ref != nil {
		return ref
	}
	_, ref := buildPersonal(root)
	return ref
}

// credentialScanPersonal runs the credential scan over a personal document.
// Agent, extension and tool names are user-defined keys: they are exempt, but
// each definition still scans as a fixed-shape object.
func credentialScanPersonal(root map[string]any) *core.RefusalError {
	creds := make(map[string]bool, len(CredentialKeys))
	for _, k := range CredentialKeys {
		creds[k] = true
	}
	for _, key := range sortedObjectKeys(root) {
		if ref := scanPersonalCredentialKey(key, root[key], creds); ref != nil {
			return ref
		}
	}
	return nil
}

func scanPersonalCredentialKey(key string, value any, creds map[string]bool) *core.RefusalError {
	path := "$" + pathDot + key
	if creds[key] {
		return refuse(CodeBadCredentials, "%s: credential key %q is never stored in configuration", path, key)
	}
	switch key {
	case personalSectionAgents:
		return scanAgentCredentialDefinitions(value, path, creds)
	case personalSectionExtensions:
		return scanExtensionCredentialDefinitions(value, path, creds)
	}
	return scanCredentialValue(value, path, creds, false)
}

func scanAgentCredentialDefinitions(raw any, path string, creds map[string]bool) *core.RefusalError {
	defs, ok := raw.(map[string]any)
	if !ok {
		return scanCredentialValue(raw, path, creds, false)
	}
	for _, name := range sortedObjectKeys(defs) {
		if ref := scanAgentDefinitionCredentials(name, defs[name], path, creds); ref != nil {
			return ref
		}
	}
	return nil
}

func scanAgentDefinitionCredentials(name string, raw any, path string, creds map[string]bool) *core.RefusalError {
	childPath := path + pathDot + name
	def, ok := raw.(map[string]any)
	if !ok {
		return scanCredentialValue(raw, childPath, creds, false)
	}
	return scanCredentialObject(def, childPath, creds, false)
}

// scanExtensionCredentialDefinitions exempts both levels of operator-chosen
// names: the extensions, and the tools each one pins.
func scanExtensionCredentialDefinitions(raw any, path string, creds map[string]bool) *core.RefusalError {
	defs, ok := raw.(map[string]any)
	if !ok {
		return scanCredentialValue(raw, path, creds, false)
	}
	for _, name := range sortedObjectKeys(defs) {
		if ref := scanExtensionCredentials(defs[name], path+pathDot+name, creds); ref != nil {
			return ref
		}
	}
	return nil
}

func scanExtensionCredentials(raw any, path string, creds map[string]bool) *core.RefusalError {
	def, ok := raw.(map[string]any)
	if !ok {
		return scanCredentialValue(raw, path, creds, false)
	}
	fields := maps.Clone(def)
	if tools, ok := fields[extensionToolsKey].(map[string]any); ok {
		delete(fields, extensionToolsKey)
		if ref := scanAgentCredentialDefinitions(tools, path+pathDot+extensionToolsKey, creds); ref != nil {
			return ref
		}
	}
	return scanCredentialObject(fields, path, creds, false)
}

// RegistryPath returns the derived discovery registry path, "" when there is
// no settings directory.
func RegistryPath(home, xdg string) string {
	settings := SettingsPath(home, xdg)
	if settings == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "projects.json")
}
