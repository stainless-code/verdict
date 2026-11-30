package run

import (
	"slices"
	"strings"
	"unicode"

	"github.com/stainless-code/verdict/internal/agentcatalog"
)

// decidesPermissions reports whether the operator's `--` tail decides the
// agent's permissions or tool set: it spells one of the row's
// PermissionFlags, DiscoveryOverrideFlags, or also, anywhere but in an
// override that only sets one of the row's model settings.
func decidesPermissions(def *agentcatalog.Launch, passthrough []string, also ...string) bool {
	return operatorSpells(withoutModelConfig(def, passthrough),
		slices.Concat(def.PermissionFlags, def.DiscoveryOverrideFlags, also))
}

// withoutModelConfig is the tail less every model-setting override. All other
// arguments stay, so one allowed override never excuses its neighbors.
func withoutModelConfig(def *agentcatalog.Launch, passthrough []string) []string {
	var rest []string
	for i := 0; i < len(passthrough); i++ {
		if _, _, ok := modelConfig(def, passthrough[i:]); ok {
			i++
			continue
		}
		rest = append(rest, passthrough[i])
	}
	return rest
}

// modelConfig reads the head of args as an override of one model setting: the
// row's config flag alone, then `key=value` as its own argument. An attached
// or `=`-joined spelling is not read, so it counts as the flag it is.
func modelConfig(def *agentcatalog.Launch, args []string) (key, value string, ok bool) {
	if len(args) < 2 || !slices.Contains(def.ModelConfigFlags, args[0]) {
		return "", "", false
	}
	key, raw, assigned := strings.Cut(args[1], inlineValue)
	value, plain := plainValue(raw)
	return key, value, assigned && plain && listedKey(def.ModelConfigKeys, key)
}

// listedKey reports a key one of patterns names, segment for segment, a `*`
// segment standing for any one table name. Only bare segments match: the
// agent may read a quoted, spaced, or deeper path as some other setting.
func listedKey(patterns []string, key string) bool {
	segments := strings.Split(key, ".")
	return slices.ContainsFunc(patterns, func(pattern string) bool {
		return slices.EqualFunc(strings.Split(pattern, "."), segments, func(want, got string) bool {
			return bareTOMLKey(got) && (want == "*" || want == got)
		})
	})
}

// plainValue is an override's value where it can only be read one way: one
// quoted string or bare text, with no further quote, escape, bracket, brace,
// or control character, and not blank. A table or array could carry anything,
// so verdict does not try to read one.
func plainValue(raw string) (string, bool) {
	text := raw
	if last := len(raw) - 1; last > 0 && (raw[0] == '"' || raw[0] == '\'') && raw[last] == raw[0] {
		text = raw[1:last]
	}
	return text, strings.TrimSpace(text) != "" && !strings.ContainsAny(text, `"'\{}[]`) &&
		!strings.ContainsFunc(text, unicode.IsControl)
}
