package cli

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// SettingsPath returns the settings file path from HOME/XDG_CONFIG_HOME.
func SettingsPath(home, xdg string) string { return config.SettingsPath(home, xdg) }

var credRe = regexp.MustCompile(`token|secret|passwd|password|pwd|auth|bearer|credential|pat|key`)

// PrefsResult carries the outcome of preference resolution.
type PrefsResult struct {
	Effective Effective
	Path      string
}

// ResolvePrefs resolves the preference layers in order: env layer, then the
// settings file layer. Warnings ride the run's warn lines; file problems
// return typed refusals. readFile injects
// file reads; env maps the process environment.
func ResolvePrefs(r *Runner, env map[string]string, readFile func(string) ([]byte, error)) (*PrefsResult, error) {
	eff := Defaults()
	warn := func(msg string) { r.Warn(msg) }
	r.Output = formatText

	resolveOutputEnv(r, env, warn)
	resolveCompactEnv(env, &eff, warn)
	resolveColorEnv(env, &eff, warn)

	path := SettingsPath(env["HOME"], env["XDG_CONFIG_HOME"])
	resolvePublishEnv(env, &eff, warn)
	if path == "" {
		reason := "HOME is unset"
		if home := env["HOME"]; home != "" {
			reason = core.Msgf("HOME %q is not an absolute path", home)
		}
		warn(reason + ", so no personal settings are read, spend limits and privacy exclusions included: " +
			"set HOME to your home directory")
		return gateMissingFile(&eff, path)
	}

	raw, err := readFile(path)
	if err != nil {
		return gateMissingFile(&eff, path)
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return nil, &RefusalError{Code: codeBadSettings, Message: core.Msgf(msgNotJSON, path)}
	}
	obj, ok := jq.AsMap(doc)
	if !ok {
		return nil, &RefusalError{Code: codeBadSettings, Message: core.Msgf(msgNotObject, path,
			strings.Join(core.SettingsTopKeys(), ", "))}
	}
	return resolveSettingsFile(r, path, obj, doc, &eff)
}

func resolveOutputEnv(r *Runner, env map[string]string, warn func(string)) {
	switch v := env["REVIEW_OUTPUT_FORMAT"]; v {
	case "":
	case formatText, formatJSON:
		r.Output = v
		if v == formatJSON {
			r.JSONMode = true
		}
	default:
		warn(fmt.Sprintf("ignoring invalid REVIEW_OUTPUT_FORMAT '%s' (want text|json)", v))
	}
}

func resolveCompactEnv(env map[string]string, eff *Effective, warn func(string)) {
	switch c := env["REVIEW_LAYOUT_COMPACT"]; c {
	case "":
	case FlagOn, FlagOff:
		eff.Compact = c
	default:
		warn(fmt.Sprintf("ignoring invalid REVIEW_LAYOUT_COMPACT '%s' (want true|false)", c))
	}
}

func resolveColorEnv(env map[string]string, eff *Effective, warn func(string)) {
	switch c := env["REVIEW_COLOR_MODE"]; c {
	case "":
	case colorAuto, colorAlways, colorNever:
		eff.Color = c
	default:
		warn(fmt.Sprintf("ignoring invalid REVIEW_COLOR_MODE '%s' (want auto|always|never)", c))
	}
}

func gateMissingFile(eff *Effective, path string) (*PrefsResult, error) {
	if ref := ValidateAttributionPlaceholders(eff.PublishAttributionText, "publish.attribution_text"); ref != nil {
		return nil, ref
	}
	return &PrefsResult{Effective: *eff, Path: path}, nil
}

// checkSettingsShape refuses a document that names a credential key or that
// carries a key outside the recognized top-level set or schema version. It is
// split out of resolveSettingsFile so each refusal stays one readable step.
func checkSettingsShape(path string, obj map[string]any, doc any) error {
	if n := countCredKeys(doc); n > 0 {
		return &RefusalError{Code: "bad-settings-credentials", Message: core.Msgf(msgCredKey, path)}
	}
	if ref := checkTopKeys(path, obj); ref != nil {
		return ref
	}
	return checkSchemaKey(path, obj)
}

func resolveSettingsFile(r *Runner, path string, obj map[string]any, doc any, eff *Effective) (*PrefsResult, error) {
	if ref := checkSettingsShape(path, obj, doc); ref != nil {
		return nil, ref
	}
	if ref := resolveOutputFile(r, path, obj); ref != nil {
		return nil, ref
	}
	if ref := resolveLayoutFile(path, obj, eff); ref != nil {
		return nil, ref
	}
	if ref := resolveColorFile(r, path, obj, eff); ref != nil {
		return nil, ref
	}
	if ref := resolvePublishFile(path, obj, eff); ref != nil {
		return nil, ref
	}
	if ref := validatePersonalSections(path, obj); ref != nil {
		return nil, ref
	}
	return &PrefsResult{Effective: *eff, Path: path}, nil
}

func checkTopKeys(path string, obj map[string]any) error {
	accepted := core.SettingsTopKeys()
	for _, k := range SortedKeys(obj) {
		if !slices.Contains(accepted, k) {
			return &RefusalError{Code: codeBadSettings, Message: core.Msgf(msgTopKey, path, k,
				strings.Join(accepted, ", "))}
		}
	}
	return nil
}

func checkSchemaKey(path string, obj map[string]any) error {
	if _, ok := obj["$schema"]; ok {
		if _, isStr := obj["$schema"].(string); !isStr {
			return &RefusalError{Code: codeBadSettings, Message: core.Msgf(msgSchemaType, path)}
		}
	}
	return nil
}

func resolveOutputFile(r *Runner, path string, obj map[string]any) error {
	v, ok := obj["output"]
	if !ok {
		return nil
	}
	vo, isObj := jq.AsMap(v)
	if !isObj {
		return &RefusalError{Code: codeBadSettings, Message: core.Msgf(msgOutputObj, path)}
	}
	for _, k := range SortedKeys(vo) {
		if k != "format" {
			return &RefusalError{Code: codeBadSettings, Message: core.Msgf(msgOutputKey, path, k)}
		}
	}
	f, ok := vo["format"]
	if !ok {
		return nil
	}
	return applyOutputFormat(r, path, f)
}

func applyOutputFormat(r *Runner, path string, f any) error {
	fs, isStr := f.(string)
	if !isStr {
		fs = jq.Str(f)
	}
	switch fs {
	case formatText, formatJSON:
		r.Output = fs
		r.JSONMode = fs == formatJSON || r.JSONPeeked
		return nil
	default:
		return &RefusalError{Code: codeBadSettings, Message: core.Msgf(msgOutputFormat, path, jq.Str(f))}
	}
}

func resolveLayoutFile(path string, obj map[string]any, eff *Effective) error {
	v, ok := obj["layout"]
	if !ok {
		return nil
	}
	vo, isObj := jq.AsMap(v)
	if !isObj {
		return &RefusalError{Code: codeBadSettings, Message: core.Msgf(msgLayoutObj, path)}
	}
	for _, k := range SortedKeys(vo) {
		if k != "compact" {
			return &RefusalError{Code: codeBadSettings, Message: core.Msgf(msgLayoutKey, path, k)}
		}
	}
	if c, ok := vo["compact"]; ok {
		return applyCompact(path, c, eff)
	}
	return nil
}

func applyCompact(path string, c any, eff *Effective) error {
	b, isBool := c.(bool)
	if !isBool {
		return &RefusalError{Code: codeBadSettings, Message: core.Msgf(msgLayoutBool, path)}
	}
	if b {
		eff.Compact = FlagOn
	} else {
		eff.Compact = FlagOff
	}
	return nil
}

func resolveColorFile(r *Runner, path string, obj map[string]any, eff *Effective) error {
	v, ok := obj["color"]
	if !ok {
		return nil
	}
	vo, isObj := jq.AsMap(v)
	if !isObj {
		return &RefusalError{Code: codeBadSettings, Message: core.Msgf(msgColorObj, path)}
	}
	for _, k := range SortedKeys(vo) {
		if k != "mode" {
			return &RefusalError{Code: codeBadSettings, Message: core.Msgf(msgColorKey, path, k)}
		}
	}
	if m, ok := vo["mode"]; ok {
		return applyColorMode(r, path, m, eff)
	}
	return nil
}

func applyColorMode(r *Runner, path string, m any, eff *Effective) error {
	ms, isStr := m.(string)
	if !isStr {
		ms = jq.Str(m)
	}
	switch ms {
	case colorAuto, colorAlways, colorNever:
		eff.Color = ms
		r.PrefColorSet = true
		return nil
	default:
		return &RefusalError{Code: codeBadSettings, Message: core.Msgf(msgColorMode, path, jq.Str(m))}
	}
}

// validatePersonalSections validates the review/spend/privacy sections
// of the settings file through the typed personal parser, so the
// loader and the fetch-time personal read share one contract. A
// section violation refuses with its typed configuration code, naming the
// settings file like every other loader refusal.
func validatePersonalSections(path string, obj map[string]any) error {
	if ref := config.ValidatePersonalSections(obj); ref != nil {
		return &RefusalError{Code: ref.Code, Message: core.Msgf("settings file %s: %s", path, core.Trusted(ref.Message))}
	}
	return nil
}

func countCredKeys(doc any) int {
	w := &credWalker{}
	w.walk(doc)
	return w.n
}

type credWalker struct {
	n int
}

func (w *credWalker) walk(v any) {
	w.walkAt(v, true)
}

func (w *credWalker) walkAt(v any, root bool) {
	switch t := v.(type) {
	case map[string]any:
		w.walkMap(t, root)
	case []any:
		for _, child := range t {
			w.walkAt(child, false)
		}
	}
}

func (w *credWalker) walkMap(t map[string]any, root bool) {
	for k, child := range t {
		w.countCredentialKey(k)
		w.walkChild(k, child, root)
	}
}

func (w *credWalker) countCredentialKey(key string) {
	if credRe.MatchString(readcommon.ASCIILower(key)) {
		w.n++
	}
}

func (w *credWalker) walkChild(key string, child any, root bool) {
	if root && key == "agents" && w.walkNamed(child) {
		return
	}
	if root && key == "extensions" && w.walkExtensions(child) {
		return
	}
	w.walkAt(child, false)
}

// walkNamed walks a map whose keys the operator chose, counting only the keys
// inside each entry. It reports false for any other value.
func (w *credWalker) walkNamed(v any) bool {
	defs, ok := v.(map[string]any)
	for _, def := range defs {
		w.walkAt(def, false)
	}
	return ok
}

// walkExtensions walks the allowlist, whose extension and tool names are the
// operator's own. It reports false for any other value.
func (w *credWalker) walkExtensions(v any) bool {
	defs, ok := v.(map[string]any)
	for _, def := range defs {
		w.walkPin(def)
	}
	return ok
}

// walkPin walks one pinned program: an extension, or one of its tools. `path`
// is a field of the format, although its name holds "pat".
func (w *credWalker) walkPin(v any) {
	def, ok := v.(map[string]any)
	if !ok {
		w.walkAt(v, false)
		return
	}
	for k, child := range def {
		w.walkPinField(k, child)
	}
}

func (w *credWalker) walkPinField(key string, child any) {
	if tools, ok := child.(map[string]any); ok && key == "tools" {
		for _, tool := range tools {
			w.walkPin(tool)
		}
		return
	}
	if key != "path" {
		w.countCredentialKey(key)
	}
	w.walkAt(child, false)
}
