package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"path/filepath"
	"testing"
)

// shellOptInField is the request field that accepts a model with a shell.
const shellOptInField = "AllowAgentShell"

// shellOptInSources are the only places the opt-in to an agent's shell is set,
// each from the flag the operator typed or from the request that carried it.
var shellOptInSources = map[string]string{
	"internal/run/run.go":          "flags.agentShell",
	"internal/loop/loop.go":        "f.agentShell",
	"internal/core/loop/phases.go": "p.req.AllowAgentShell",
}

// TestOnlyTheOperatorsFlagSetsTheShellOptIn fails when anything but run's and
// loop's --allow-agent-shell can set the opt-in: a repository's
// configuration, the environment, settings, MCP, or pkg/verdict.
func TestOnlyTheOperatorsFlagSetsTheShellOptIn(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	got := map[string]string{}
	for _, path := range gitSpawnSources(t, root) {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		if from := shellOptInsIn(t, path); from != "" {
			got[filepath.ToSlash(rel)] = from
		}
	}
	if !maps.Equal(got, shellOptInSources) {
		t.Errorf("AllowAgentShell is set at %v, want %v", got, shellOptInSources)
	}
}

// shellOptInsIn is every expression the file sets the opt-in from, run
// together, "" when it sets none.
func shellOptInsIn(t *testing.T, path string) string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var from string
	ast.Inspect(file, func(n ast.Node) bool {
		from += shellOptInSet(n)
		return true
	})
	return from
}

// shellOptInSet is the expression n sets the opt-in from, "" when it does not.
func shellOptInSet(n ast.Node) string {
	switch node := n.(type) {
	case *ast.KeyValueExpr:
		return shellOptInKey(node)
	case *ast.AssignStmt:
		return shellOptInAssigned(node)
	default:
		return ""
	}
}

func shellOptInKey(node *ast.KeyValueExpr) string {
	if key, ok := node.Key.(*ast.Ident); ok && key.Name == shellOptInField {
		return types.ExprString(node.Value)
	}
	return ""
}

func shellOptInAssigned(node *ast.AssignStmt) string {
	for i, target := range node.Lhs {
		if sel, ok := target.(*ast.SelectorExpr); ok && sel.Sel.Name == shellOptInField {
			return types.ExprString(node.Rhs[min(i, len(node.Rhs)-1)])
		}
	}
	return ""
}
