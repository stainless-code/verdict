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

var shellOptInSources = map[string]map[string]string{
	"AllowAgentShell": {
		"internal/backtest/backtest.go":          "f.agentShell",
		"internal/core/backtest/replay.go":       "s.req.AllowAgentShell",
		"internal/core/demo/service.go":          "req.AllowAgentShell",
		"internal/core/loop/phases.go":           "p.req.AllowAgentShell",
		"internal/core/reviewflow/reviewflow.go": "l.AllowAgentShell",
		"internal/demo/demo.go":                  "f.agentShell",
		"internal/drain/verb.go":                 "fl.agentShell",
		"internal/loop/loop.go":                  "f.agentShell",
		"internal/run/run.go":                    "flags.agentShell",
	},
	"AllowAgentTooling": {
		"internal/backtest/backtest.go":          "f.agentTooling",
		"internal/core/backtest/replay.go":       "s.req.AllowAgentTooling",
		"internal/core/demo/service.go":          "req.AllowAgentTooling",
		"internal/core/loop/phases.go":           "p.req.AllowAgentTooling",
		"internal/core/reviewflow/reviewflow.go": "l.AllowAgentTooling",
		"internal/demo/demo.go":                  "f.agentTooling",
		"internal/drain/verb.go":                 "fl.agentTooling",
		"internal/loop/loop.go":                  "f.agentTooling",
		"internal/run/run.go":                    "flags.agentTooling",
	},
	"AllowShell": {"internal/run/run.go": "flags.allowShell"},
}

func TestOnlyTheOperatorsFlagSetsTheShellOptIn(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	sources := gitSpawnSources(t, root)
	for field, want := range shellOptInSources {
		if got := shellOptInSetters(t, root, sources, field); !maps.Equal(got, want) {
			t.Errorf("%s is set at %v, want %v", field, got, want)
		}
	}
}

func shellOptInSetters(t *testing.T, root string, sources []string, field string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, path := range sources {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		if from := shellOptInsIn(t, path, field); from != "" {
			got[filepath.ToSlash(rel)] = from
		}
	}
	return got
}

func shellOptInsIn(t *testing.T, path, field string) string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var from string
	ast.Inspect(file, func(n ast.Node) bool {
		from += shellOptInSet(n, field)
		return true
	})
	return from
}

func shellOptInSet(n ast.Node, field string) string {
	switch node := n.(type) {
	case *ast.KeyValueExpr:
		return shellOptInKey(node, field)
	case *ast.AssignStmt:
		return shellOptInAssigned(node, field)
	default:
		return ""
	}
}

func shellOptInKey(node *ast.KeyValueExpr, field string) string {
	if key, ok := node.Key.(*ast.Ident); ok && key.Name == field {
		return types.ExprString(node.Value)
	}
	return ""
}

func shellOptInAssigned(node *ast.AssignStmt, field string) string {
	for i, target := range node.Lhs {
		if sel, ok := target.(*ast.SelectorExpr); ok && sel.Sel.Name == field {
			return types.ExprString(node.Rhs[min(i, len(node.Rhs)-1)])
		}
	}
	return ""
}
