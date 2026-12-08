package archtest

import (
	"go/ast"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// gateDir is the package whose [hostsandbox.NewGate] filters a bubblewrap
// launch and drops its capabilities. testenvDir only asks, for the tests,
// whether the host can sandbox at all.
const (
	gateDir    = "internal/hostsandbox"
	testenvDir = "internal/testenv"
)

// bwrapBuilders are the places that spell a bubblewrap argv, each with the
// function of its package that holds what is built there.
var bwrapBuilders = map[string]string{
	"internal/core/extension/sandbox.go: mountArgs": "bwrapped",
	"internal/core/run/sandbox.go: bwrapReviewHead": "gated",
	"internal/core/verify/sandbox.go: bwrapArgv":    "spawn",
}

// TestBwrapLaunchesGoThroughTheGate fails when non-test code spells a
// bubblewrap argv somewhere new, or a builder's package no longer hands its
// launch to the gate. A launch outside it runs with no system call filter.
// It is a syntactic guard: that each launch is held is also proven by the
// tests that run one.
func TestBwrapLaunchesGoThroughTheGate(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	var sources []sourceFile
	for _, file := range gitSpawnSources(t, root) {
		sources = append(sources, parseSource(t, root, file))
	}
	built := bwrapBuilt(sources)
	for _, site := range built {
		if _, ok := bwrapBuilders[site]; !ok {
			t.Errorf("%s spells a bubblewrap argv: hand it to hostsandbox.NewGate and list it in bwrapBuilders", site)
		}
	}
	for _, site := range slices.Sorted(maps.Keys(bwrapBuilders)) {
		file, _, _ := strings.Cut(site, ":")
		switch holder := bwrapBuilders[site]; {
		case !slices.Contains(built, site):
			t.Errorf("%s builds no bubblewrap argv: take it out of bwrapBuilders", site)
		case !callsTheGate(sources, path.Dir(file), holder):
			t.Errorf("%s: %s no longer calls hostsandbox.NewGate", site, holder)
		}
	}
}

// bwrapBuilt is every site that spells a bubblewrap argv outside the gate's
// own package and the tests' probe.
func bwrapBuilt(sources []sourceFile) []string {
	var built []string
	for _, file := range sources {
		if dir := path.Dir(file.name); dir != gateDir && dir != testenvDir {
			built = append(built, bwrapSites(file)...)
		}
	}
	return built
}

// TestBwrapGuardFires proves the guard sees an argv that names the tool and
// one that only binds the host's root, and misses a mere mention.
func TestBwrapGuardFires(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	file := filepath.Join(root, "spawn.go")
	src := `package fixture

var head = []string{hostsandbox.ROBind, "/", "/"}

func named() []string { return []string{hostsandbox.BwrapTool, "true"} }

func literal() { _ = exec.Command("bwrap", "true") }

func mentioned(tool string) bool { return tool == hostsandbox.BwrapTool }
`
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	want := []string{"spawn.go: head", "spawn.go: named", "spawn.go: literal"}
	if got := bwrapSites(parseSource(t, root, file)); !slices.Equal(got, want) {
		t.Errorf("sites = %q, want %q", got, want)
	}
}

// bwrapSites names each top-level declaration of file that spells a
// bubblewrap argv.
func bwrapSites(file sourceFile) []string {
	var sites []string
	for _, decl := range file.tree.Decls {
		if holdsNode(decl, spellsBwrap) {
			sites = append(sites, file.name+": "+declName(decl))
		}
	}
	return sites
}

// holdsNode reports whether match holds for a node of the tree at root.
func holdsNode(root ast.Node, match func(ast.Node) bool) bool {
	found := false
	ast.Inspect(root, func(n ast.Node) bool {
		found = found || match(n)
		return !found
	})
	return found
}

// spellsBwrap is the tool as a list element or an exec argument, or a bind of
// the host's root.
func spellsBwrap(n ast.Node) bool {
	if list, ok := n.(*ast.CompositeLit); ok {
		return slices.ContainsFunc(list.Elts, namesBwrap) || bindsHostRoot(list.Elts)
	}
	call, ok := n.(*ast.CallExpr)
	return ok && slices.Contains([]string{"Command", "CommandContext"}, callName(call.Fun)) &&
		slices.ContainsFunc(call.Args, namesBwrap)
}

func namesBwrap(e ast.Expr) bool {
	if ident, ok := e.(*ast.Ident); ok {
		return ident.Name == "bwrapTool"
	}
	if selected, ok := e.(*ast.SelectorExpr); ok {
		return selected.Sel.Name == "BwrapTool"
	}
	value, ok := stringValue(e)
	return ok && value == "bwrap"
}

func bindsHostRoot(elements []ast.Expr) bool {
	for i := 1; i+1 < len(elements); i++ {
		from, _ := stringValue(elements[i])
		to, _ := stringValue(elements[i+1])
		if from == "/" && to == "/" {
			return true
		}
	}
	return false
}

func callName(fun ast.Expr) string {
	if ident, ok := fun.(*ast.Ident); ok {
		return ident.Name
	}
	if selected, ok := fun.(*ast.SelectorExpr); ok {
		return selected.Sel.Name
	}
	return ""
}

func callsNewGate(n ast.Node) bool {
	call, ok := n.(*ast.CallExpr)
	return ok && callName(call.Fun) == "NewGate"
}

// callsTheGate reports whether a function named holder in the package at dir
// calls NewGate.
func callsTheGate(sources []sourceFile, dir, holder string) bool {
	return slices.ContainsFunc(sources, func(file sourceFile) bool {
		return path.Dir(file.name) == dir && slices.ContainsFunc(file.tree.Decls, func(decl ast.Decl) bool {
			return declName(decl) == holder && holdsNode(decl, callsNewGate)
		})
	})
}
