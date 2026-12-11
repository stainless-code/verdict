package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

var launchVerbs = []string{"backtest", "demo", "drain", "loop", "run"}

func TestLaunchVerbsRenderHintsByVerb(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	fset := token.NewFileSet()
	for _, verb := range launchVerbs {
		checkVerbDir(t, fset, filepath.Join(root, "internal", verb))
	}
}

func checkVerbDir(t *testing.T, fset *token.FileSet, dir string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("%s holds no source (%v); the guard would pass vacuously", dir, err)
	}
	for _, path := range files {
		if !strings.HasSuffix(path, "_test.go") {
			checkVerbHints(t, fset, path)
		}
	}
}

func checkVerbHints(t *testing.T, fset *token.FileSet, path string) {
	t.Helper()
	file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "RefusalHint" && sel.Sel.Name != "HintFor") {
			return true
		}
		t.Errorf("%s: %s skips the verb's own line; use core.VerbRefusalHint",
			fset.Position(sel.Pos()), sel.Sel.Name)
		return true
	})
}
