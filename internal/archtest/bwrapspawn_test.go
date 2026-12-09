package archtest

import (
	"go/ast"
	"go/token"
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
// function of its package that holds what is built there. A holder reaches the
// gate by calling hostsandbox.NewGate or by calling hostsandbox.Run, which
// [TestRunGatesEveryLaunch] holds to arm a gate for every launch it spawns.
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
			t.Errorf("%s: %s no longer calls hostsandbox.NewGate or hostsandbox.Run", site, holder)
		}
	}
}

// TestRunGatesEveryLaunch fails when hostsandbox.Run, which the launchers hand
// their launch to instead of calling NewGate themselves, spawns anything but
// what a gate it armed built: every spawn is of that gate's argv and files.
func TestRunGatesEveryLaunch(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	found := false
	for _, file := range gitSpawnSources(t, root) {
		source := parseSource(t, root, file)
		if path.Dir(source.name) != gateDir {
			continue
		}
		found = found || declaresRun(source)
		if problem := runGateProblem(source); problem != "" {
			t.Error(source.name + ": " + problem)
		}
	}
	if !found {
		t.Errorf("%s declares no Run: the launchers' gate is gone, update bwrapBuilders", gateDir)
	}
}

// TestRunGateGuardFires proves the guard accepts a Run that spawns what its
// gate built and rejects each way of spawning past it.
func TestRunGateGuardFires(t *testing.T) {
	t.Parallel()
	const head = "package fixture\n\nfunc Run(l *Launch, spawn func([]string, []*os.File)) {\n"
	tests := []struct {
		name, body string
		clean      bool
	}{
		{"gated", "for {\n\tgate, _ := NewGate(l.Argv)\n\tspawn(gate.Argv, gate.Files)\n}\n", true},
		{"spawns the launch itself", "gate, _ := NewGate(l.Argv)\n_ = gate\nspawn(l.Argv, l.Extra)\n", false},
		{"spawns a mix", "gate, _ := NewGate(l.Argv)\nspawn(gate.Argv, l.Extra)\n", false},
		{"arms no gate", "spawn(l.Argv, l.Extra)\n", false},
		{"spawns nothing", "gate, _ := NewGate(l.Argv)\n_ = gate\n", false},
		{"spawns before arming", "spawn(l.Argv, l.Extra)\ngate, _ := NewGate(l.Argv)\nspawn(gate.Argv, gate.Files)\n", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := runGateProblem(fixtureSource(t, head+tc.body+"}\n")); (got == "") != tc.clean {
				t.Errorf("problem = %q, want clean = %v", got, tc.clean)
			}
		})
	}
}

// fixtureSource parses src as the one file of a fixture package.
func fixtureSource(t *testing.T, src string) sourceFile {
	t.Helper()
	root := t.TempDir()
	file := filepath.Join(root, "run.go")
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return parseSource(t, root, file)
}

// declaresRun reports whether file declares the function Run.
func declaresRun(file sourceFile) bool {
	return runDecl(file) != nil
}

func runDecl(file sourceFile) *ast.FuncDecl {
	for _, decl := range file.tree.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "Run" && fn.Recv == nil && fn.Body != nil {
			return fn
		}
	}
	return nil
}

// runGateProblem says what is wrong with file's Run, if it declares one: it
// arms no gate, or spawns something no gate built. A spawn is a call of the
// spawn parameter; it must come after the gate is armed and take only that
// gate's fields.
func runGateProblem(file sourceFile) string {
	fn := runDecl(file)
	if fn == nil {
		return ""
	}
	gate, armed := armedGate(fn.Body)
	if gate == "" {
		return "Run arms no gate with NewGate"
	}
	return spawnProblem(fn.Body, gate, armed)
}

// armedGate is the variable body assigns NewGate's result to, and where.
func armedGate(body *ast.BlockStmt) (gate string, armed token.Pos) {
	ast.Inspect(body, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok || len(assign.Rhs) != 1 || len(assign.Lhs) == 0 || !callsNewGate(assign.Rhs[0]) {
			return true
		}
		if ident, ok := assign.Lhs[0].(*ast.Ident); ok {
			gate, armed = ident.Name, assign.Pos()
		}
		return true
	})
	return gate, armed
}

// spawnProblem says what is wrong with the calls of spawn in body, if any:
// none, one before the gate was armed, or one of anything but the gate's
// fields.
func spawnProblem(body *ast.BlockStmt, gate string, armed token.Pos) string {
	spawns, problem := 0, ""
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || callName(call.Fun) != "spawn" {
			return true
		}
		spawns++
		if call.Pos() < armed || len(call.Args) == 0 ||
			slices.ContainsFunc(call.Args, func(e ast.Expr) bool { return !fieldOf(e, gate) }) {
			problem = "Run spawns something its gate did not build: pass only the gate's Argv and Files"
		}
		return true
	})
	if spawns == 0 {
		return "Run spawns nothing"
	}
	return problem
}

// fieldOf reports whether e is a field of the variable named of.
func fieldOf(e ast.Expr, of string) bool {
	selected, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	ident, ok := selected.X.(*ast.Ident)
	return ok && ident.Name == of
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

// callsHostsandboxRun is a call of hostsandbox.Run, the gated launcher; a bare
// Run, or one of another receiver, such as a commander's, is not.
func callsHostsandboxRun(n ast.Node) bool {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return false
	}
	selected, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selected.Sel.Name != "Run" {
		return false
	}
	pkg, ok := selected.X.(*ast.Ident)
	return ok && pkg.Name == "hostsandbox"
}

// callsTheGate reports whether a function named holder in the package at dir
// calls NewGate or hostsandbox.Run.
func callsTheGate(sources []sourceFile, dir, holder string) bool {
	return slices.ContainsFunc(sources, func(file sourceFile) bool {
		return path.Dir(file.name) == dir && slices.ContainsFunc(file.tree.Decls, func(decl ast.Decl) bool {
			return declName(decl) == holder && (holdsNode(decl, callsNewGate) || holdsNode(decl, callsHostsandboxRun))
		})
	})
}
