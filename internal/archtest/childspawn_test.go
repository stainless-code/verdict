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

var unhomed = map[string]string{
	"internal/core/exec/exec_windows.go: taskkillTree": "a system tool that reads no home, " +
		"and the kill must run even where there is none to give",
	"internal/core/exec/runner.go: childEnviron": "reads the environment and starts nothing",
	"internal/hostsandbox/members_unix.go: getent": "runs with an empty environment, " +
		"so nothing inherited narrows what it reports",
}

var testOnlyDirs = []string{"internal/golden", "internal/golden/stubshim", "internal/testenv"}

var rawSpawns = map[string][]string{
	"os":      {"StartProcess"},
	"syscall": {"Exec", "ForkExec", "StartProcess"},
}

func TestEveryChildProcessGetsAnAbsoluteHome(t *testing.T) {
	t.Parallel()
	found := shippedUnhomedSpawns(t)
	for _, site := range found {
		if _, ok := unhomed[site]; !ok {
			t.Errorf("%s starts a process outside childenv.Apply: call it once Env and Dir are set", site)
		}
	}
	for _, site := range slices.Sorted(maps.Keys(unhomed)) {
		if !slices.Contains(found, site) {
			t.Errorf("%s builds no process of its own: take it out of unhomed", site)
		}
	}
}

func shippedUnhomedSpawns(t *testing.T) []string {
	t.Helper()
	root := moduleRoot(t)
	var found []string
	for _, name := range gitSpawnSources(t, root) {
		file := parseSource(t, root, name)
		if !slices.Contains(testOnlyDirs, path.Dir(file.name)) {
			found = append(found, unhomedSpawns(file)...)
		}
	}
	return found
}

func TestChildSpawnGuardFires(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	name := filepath.Join(root, "spawn.go")
	src := `package fixture

import (
	osexec "os/exec"
	"syscall"
)

func bare() { _ = osexec.Command("gh").Run() }

func overwritten() {
	cmd := osexec.Command("gh")
	_ = childenv.Apply(cmd)
	cmd.Env = nil
}

func second() {
	cmd := osexec.Command("gh")
	_ = childenv.Apply(cmd)
	_ = osexec.Command("glab").Run()
}

var build = osexec.CommandContext

func literal() { _ = &osexec.Cmd{Path: "gh"} }

func raw() { _ = syscall.Exec("gh", nil, nil) }

func settled() {
	cmd := osexec.Command("gh")
	cmd.Env = nil
	_ = childenv.Apply(cmd)
	_ = osexec.LookPath
}
`
	if err := os.WriteFile(name, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	got := unhomedSpawns(parseSource(t, root, name))
	want := []string{
		"spawn.go: bare", "spawn.go: overwritten", "spawn.go: second",
		"spawn.go: package level", "spawn.go: literal", "spawn.go: raw",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("flagged %q, want %q", got, want)
	}
}

func unhomedSpawns(file sourceFile) []string {
	imported := importPaths(file.tree)
	var bad []string
	for _, decl := range file.tree.Decls {
		where := "package level"
		if fn, ok := decl.(*ast.FuncDecl); ok {
			where = fn.Name.Name
		}
		seen := &spawnUse{imported: imported}
		ast.Inspect(decl, seen.visit)
		if !seen.settled() {
			bad = append(bad, file.name+": "+where)
		}
	}
	return bad
}

func importPaths(file *ast.File) map[string]string {
	imported := map[string]string{}
	for _, spec := range file.Imports {
		from := strings.Trim(spec.Path.Value, `"`)
		local := path.Base(from)
		if spec.Name != nil {
			local = spec.Name.Name
		}
		imported[local] = from
	}
	return imported
}

type spawnUse struct {
	imported       map[string]string
	built, applied []token.Pos
	lastEnv        token.Pos
	raw            bool
}

func (u *spawnUse) settled() bool {
	if u.raw || len(u.built) == 0 {
		return !u.raw
	}
	if len(u.applied) < len(u.built) {
		return false
	}
	last := slices.Max(u.applied)
	return last > slices.Max(u.built) && last > u.lastEnv
}

func (u *spawnUse) visit(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.SelectorExpr:
		u.selector(n)
	case *ast.CompositeLit:
		if sel, ok := n.Type.(*ast.SelectorExpr); ok && u.from(sel) == "os/exec" && sel.Sel.Name == "Cmd" {
			u.built = append(u.built, n.Pos())
		}
	case *ast.AssignStmt:
		u.assign(n)
	default:
	}
	return true
}

func (u *spawnUse) from(sel *ast.SelectorExpr) string {
	if pkg, ok := sel.X.(*ast.Ident); ok {
		return u.imported[pkg.Name]
	}
	return ""
}

func (u *spawnUse) selector(sel *ast.SelectorExpr) {
	from, name := u.from(sel), sel.Sel.Name
	switch {
	case from == "os/exec" && (name == "Command" || name == "CommandContext"):
		u.built = append(u.built, sel.Pos())
	case slices.Contains(rawSpawns[from], name):
		u.raw = true
	case name == "Apply" && isIdent(sel.X, "childenv"):
		u.applied = append(u.applied, sel.Pos())
	}
}

func (u *spawnUse) assign(stmt *ast.AssignStmt) {
	for _, lhs := range stmt.Lhs {
		if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "Env" {
			u.lastEnv = max(u.lastEnv, stmt.Pos())
		}
	}
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}
