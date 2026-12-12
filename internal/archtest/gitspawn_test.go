package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var gitSpawnSourceDirs = []string{"bench", "cmd", "internal", "pkg"}

const gitHelperDir = "internal/gitcmd"

var gitNamingCalls = []string{"ExitFailure", "checkTool", "LookPath"}

var gitLabelConsts = map[string]string{
	"fetchedViaGit": "the demo's source label for a locally read diff",
}

func TestGitSpawnsGoThroughTheHelper(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	var bad []string
	for _, path := range gitSpawnSources(t, root) {
		bad = append(bad, unroutedGitLiterals(t, root, path)...)
	}
	if len(bad) > 0 {
		t.Errorf("git spawned outside %s (build the argv with gitcmd.Argv and the env with gitcmd.Env):\n%s",
			gitHelperDir, strings.Join(bad, "\n"))
	}
}

func TestGitSpawnGuardFires(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "internal", "fixture", "spawn.go")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	src := `package fixture

import "os/exec"

const bin = "git"

func spawn(r interface{ ExitFailure(string) error }) {
	_ = []string{"git", "status"}
	_ = exec.Command("git", "status")
	_ = r.ExitFailure("git")
	_ = map[string]string{"git": "tool"}
	_ = exec.Command("g"+"it", "status")
	_ = exec.Command("sh", "-c", "cd x && git status")
	_ = []string{"/bin/bash", "-c", "git push"}
	_ = exec.Command("sh", "-c", "digit status")
}
`
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	got := unroutedGitLiterals(t, root, path)
	want := []string{
		"internal/fixture/spawn.go:5",
		"internal/fixture/spawn.go:8",
		"internal/fixture/spawn.go:9",
		"internal/fixture/spawn.go:12",
		"internal/fixture/spawn.go:13",
		"internal/fixture/spawn.go:14",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("flagged %q, want %q", got, want)
	}
}

func gitSpawnSources(t *testing.T, root string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(root, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range gitSpawnSourceDirs {
		if err := filepath.WalkDir(filepath.Join(root, dir), collectGoSources(root, &paths)); err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	return slices.DeleteFunc(paths, func(p string) bool {
		return !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go")
	})
}

func collectGoSources(root string, paths *[]string) fs.WalkDirFunc {
	return func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && (d.Name() == "testdata" || filepath.ToSlash(rel(root, path)) == gitHelperDir):
			return fs.SkipDir
		case !d.IsDir():
			*paths = append(*paths, path)
		}
		return nil
	}
}

func unroutedGitLiterals(t *testing.T, root, path string) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var bad []string
	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		var parent ast.Node
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		if spellsGit(n, parent) {
			bad = append(bad, filepath.ToSlash(rel(root, path))+":"+strconv.Itoa(fset.Position(n.Pos()).Line))
		}
		stack = append(stack, n)
		return true
	})
	return bad
}

func spellsGit(n, parent ast.Node) bool {
	switch n := n.(type) {
	case *ast.BasicLit:
		v, ok := stringValue(n)
		return ok && v == "git" && !allowedGitUse(n, parent)
	case *ast.BinaryExpr:
		v, ok := stringValue(n)
		return ok && v == "git"
	case *ast.CallExpr:
		return shellRunsGit(n.Args)
	case *ast.CompositeLit:
		return shellRunsGit(n.Elts)
	default:
		return false
	}
}

func stringValue(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(e.Value)
		return v, err == nil
	case *ast.BinaryExpr:
		left, lok := stringValue(e.X)
		right, rok := stringValue(e.Y)
		return left + right, e.Op == token.ADD && lok && rok
	default:
		return "", false
	}
}

var shellScriptGit = regexp.MustCompile(`(^|[\s;&|(])git\s`)

func shellRunsGit(elts []ast.Expr) bool {
	shell, script := false, false
	for _, e := range elts {
		v, ok := stringValue(e)
		if !ok {
			continue
		}
		name := v[strings.LastIndexByte(v, '/')+1:]
		shell = shell || name == "sh" || name == "bash"
		script = script || shellScriptGit.MatchString(v)
	}
	return shell && script
}

func allowedGitUse(lit *ast.BasicLit, parent ast.Node) bool {
	switch p := parent.(type) {
	case *ast.CallExpr:
		sel, ok := p.Fun.(*ast.SelectorExpr)
		return ok && slices.Contains(gitNamingCalls, sel.Sel.Name)
	case *ast.KeyValueExpr:
		return p.Key == lit
	case *ast.ValueSpec:
		return len(p.Names) == 1 && gitLabelConsts[p.Names[0].Name] != ""
	default:
		return false
	}
}

func rel(root, path string) string {
	r, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return r
}
