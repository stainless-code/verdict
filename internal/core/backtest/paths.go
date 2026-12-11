package backtest

import (
	"path"
	"slices"
	"strings"
)

var lockfiles = map[string]bool{
	"bun.lock":          true,
	"bun.lockb":         true,
	"Cargo.lock":        true,
	"composer.lock":     true,
	"Gemfile.lock":      true,
	"go.sum":            true,
	"package-lock.json": true,
	"pnpm-lock.yaml":    true,
	"poetry.lock":       true,
	"yarn.lock":         true,
}

func pathClass(p string) string {
	clean := path.Clean(p)
	for part := range strings.SplitSeq(clean, "/") {
		switch part {
		case "vendor":
			return reasonVendor
		case "node_modules":
			return reasonNodeModules
		case "third_party":
			return reasonThirdParty
		}
	}
	if generatedPath(clean) {
		return reasonGenerated
	}
	return ""
}

func generatedPath(p string) bool {
	base := path.Base(p)
	switch {
	case strings.HasSuffix(base, ".pb.go"):
		return true
	case strings.HasPrefix(base, "zz_generated."):
		return true
	case strings.HasSuffix(base, ".gen.go"):
		return true
	case lockfiles[base]:
		return true
	default:
		return false
	}
}

func docsTestOnly(paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	return !slices.ContainsFunc(paths, func(p string) bool { return !docsOrTest(p) })
}

func docsOrTest(p string) bool {
	clean := path.Clean(p)
	base := path.Base(clean)
	parts := strings.Split(clean, "/")
	if parts[0] == "docs" || parts[0] == "test" || parts[0] == "tests" || parts[0] == "testdata" {
		return true
	}
	if slices.Contains(parts[:len(parts)-1], "__tests__") {
		return true
	}
	switch {
	case strings.HasSuffix(base, ".md"), strings.HasSuffix(base, ".mdx"), strings.HasSuffix(base, ".rst"):
		return true
	case strings.HasSuffix(base, "_test.go"):
		return true
	case strings.HasSuffix(base, ".test.js"), strings.HasSuffix(base, ".test.ts"):
		return true
	case strings.HasSuffix(base, ".spec.js"), strings.HasSuffix(base, ".spec.ts"):
		return true
	case strings.HasPrefix(base, "README"), strings.HasPrefix(base, "CHANGELOG"), strings.HasPrefix(base, "LICENSE"):
		return true
	default:
		return false
	}
}

func blankLine(text string) bool {
	return strings.TrimSpace(text) == ""
}
