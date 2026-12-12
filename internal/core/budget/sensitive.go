package budget

import "slices"

var builtinSensitivePathGlobs = []string{
	"**/auth/**",
	"**/security/**",
	"**/migrations/**",
	"**/billing/**",
	".github/workflows/**",
}

// BuiltinSensitive returns the built-in sensitive-path globs in match order.
// The caller owns the slice: it extends with the repository's globs and never
// mutates the built-in list.
func BuiltinSensitive() []string { return slices.Clone(builtinSensitivePathGlobs) }
