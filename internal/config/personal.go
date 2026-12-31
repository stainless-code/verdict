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

// KnownEstimateSetting says where the operator asked for a known estimate, for
// a refusal that follows from it.
func KnownEstimateSetting(env map[string]string) string {
	file := SettingsPath(env["HOME"], env["XDG_CONFIG_HOME"])
	if file == "" {
		file = "your settings file"
	}
	return "spend.require_known_estimate in " + file
}

// PersonalSpend holds the operator authorization limit and the strictness
// guards, plus the price table a token-only agent CLI is measured against.
// The repository can never raise the personal limit: spend is a constraint,
// never a default.
type PersonalSpend struct {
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
	LoopbackPorts     []int
	EgressHosts       []string
	ReviewUnixSockets bool
	VerifyUnixSockets bool
}

// PersonalAgent is one operator-defined run agent from the prefs file. It has
// the same launch fields as a shipped row; Source is set by the run service,
// never by the document.
type PersonalAgent struct {
	Name        string
	Binary      string
	PromptFlag  string
	ModelFlag   string
	Install     string
	ProbeMatch  string
	Shell       string
	Args        []string
	ProbeArgs   []string
	StatePaths  []string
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
	Review     Partial
	Spend      PersonalSpend
	Privacy    PersonalPrivacy
	Sandbox    PersonalSandbox
	Packs      []string
	Agents     []PersonalAgent
	Extensions []PersonalExtension
}

const spendPath = "$.spend"

const packsPath = "$.packs"

const (
	agentsPath = "$.agents"
	pathDot    = "."
)

const sandboxPath = "$.sandbox"

const (
	loopbackPortsPath = sandboxPath + pathDot + "loopback_ports"
	egressHostsPath   = sandboxPath + pathDot + "egress_hosts"
	reviewSocketsKey  = "review_unix_sockets"
	verifySocketsKey  = "verify_unix_sockets"
)

const (
	minLoopbackPort  = 1
	maxLoopbackPort  = 65535
	maxLoopbackPorts = 64
)

const (
	wantObjectMsg = "want an object, got %s"
	binaryField   = ".binary"
)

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

func agentRefuse(path, format string, args ...any) *core.RefusalError {
	return refuse(CodeBadSettings, "%s: %s", path, fmt.Sprintf(format, args...))
}

func checkPresent(root map[string]any, key string, check func(any) *core.RefusalError) *core.RefusalError {
	raw, ok := root[key]
	if !ok {
		return nil
	}
	return check(raw)
}

func flatKeys(path string, fields []string) func(any) *core.RefusalError {
	return func(raw any) *core.RefusalError {
		obj, isObj := raw.(map[string]any)
		if !isObj {
			return nil
		}
		return checkKeys(path, obj, fields)
	}
}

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

func assignSection[T any](dst *T, val T, ref *core.RefusalError) *core.RefusalError {
	if ref != nil {
		return ref
	}
	*dst = val
	return nil
}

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

const pricesKey = "prices"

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
	ref = agentLaunchFields(entry, path, &row)
	return row, ref
}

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

func agentArgs(entry map[string]any, path string) ([]string, *core.RefusalError) {
	return agentStringArray(entry, "args", path)
}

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
