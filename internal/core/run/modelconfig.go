package run

import (
	"slices"
	"strings"
	"unicode"

	"github.com/stainless-code/verdict/internal/agentcatalog"
)

func decidesPermissions(def *agentcatalog.Launch, passthrough []string, also ...string) bool {
	return operatorSpells(withoutModelConfig(def, passthrough),
		slices.Concat(def.PermissionFlags, def.DiscoveryOverrideFlags, also))
}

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

func modelConfig(def *agentcatalog.Launch, args []string) (key, value string, ok bool) {
	if len(args) < 2 || !slices.Contains(def.ModelConfigFlags, args[0]) {
		return "", "", false
	}
	key, raw, assigned := strings.Cut(args[1], inlineValue)
	value, plain := plainValue(raw)
	return key, value, assigned && plain && listedKey(def.ModelConfigKeys, key)
}

func listedKey(patterns []string, key string) bool {
	segments := strings.Split(key, ".")
	return slices.ContainsFunc(patterns, func(pattern string) bool {
		return slices.EqualFunc(strings.Split(pattern, "."), segments, func(want, got string) bool {
			return bareTOMLKey(got) && (want == "*" || want == got)
		})
	})
}

func plainValue(raw string) (string, bool) {
	text := raw
	if last := len(raw) - 1; last > 0 && (raw[0] == '"' || raw[0] == '\'') && raw[last] == raw[0] {
		text = raw[1:last]
	}
	return text, strings.TrimSpace(text) != "" && !strings.ContainsAny(text, `"'\{}[]`) &&
		!strings.ContainsFunc(text, unicode.IsControl)
}
