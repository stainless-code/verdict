package archtest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

var storePrimitives = []string{"internal/atomic", "internal/storelock", "internal/storepath"}

var unshippedTrees = []string{
	"cmd/crossplatforms", "cmd/schemagen", "cmd/tsgen", "internal/archtest", "internal/core/corpus/corpustest",
	"internal/golden", "internal/readgolden", "internal/testenv", "internal/testkit",
}

var readOnly = map[string]bool{
	"internal/atomic.ReadFileRetry": true, "internal/atomic.Transient": true, "internal/atomic.Staged": true,
	"internal/storelock.LockPath": true, "internal/storepath.Check": true,
	"internal/storepath.CheckDir": true, "internal/storepath.CheckFile": true,
	"internal/storepath.CheckTail": true, "internal/storepath.IsLink": true,
	"internal/storepath.Linked": true,
}

var mutators = map[string]bool{
	"Chmod": true, "Chown": true, "Chtimes": true, "Lchown": true,
	"Create": true, "CreateTemp": true, "Link": true, "Mkdir": true, "MkdirAll": true, "MkdirTemp": true,
	"OpenFile": true, "Remove": true, "RemoveAll": true, "Rename": true, "Symlink": true, "Truncate": true,
	"WriteFile": true,
}

var directMutations = map[string]int{
	"internal/config/state.go":         2,
	"internal/core/fetch/context.go":   6,
	"internal/core/fix/promote.go":     4,
	"internal/core/learn/lifecycle.go": 3,
	"internal/core/learn/propose.go":   2,
	"internal/core/pack/add.go":        12,
	"internal/core/run/supersede.go":   4,
	"internal/core/verify/receipt.go":  1,
	"internal/core/verify/share.go":    4,
	"internal/readcommon/rounds.go":    3,
	"internal/repro/repro.go":          3,

	"internal/core/journal/journal.go": 1,
	"internal/kb/credit.go":            1,

	"internal/contenttree/export.go":         1,
	"internal/core/extension/conformance.go": 1,
	"internal/core/extension/pin.go":         2,
	"internal/core/exec/mark_darwin.go":      1,
	"internal/contenttree/copy.go":           1,
	"internal/contenttree/copyconvert.go":    3,
	"internal/contenttree/copyfile.go":       2,
	"internal/contenttree/copystage.go":      1,
	"internal/contenttree/files.go":          4,
	"internal/contenttree/normalize.go":      1,
	"internal/reviewstate/git.go":            2,
	"internal/core/fetch/providers.go":       1,
	"internal/core/post/host_azure.go":       1,
	"internal/core/run/clonedcopy.go":        2,
	"internal/core/run/confine.go":           6,
	"internal/core/run/ephemeral.go":         2,
	"internal/core/run/logindb.go":           1,
	"internal/core/run/pack.go":              3,
	"internal/core/run/sandbox.go":           2,
	"internal/curlauth/curlauth.go":          1,
	"internal/drain/post.go":                 1,
	"internal/hostsandbox/hostsandbox.go":    1,

	"internal/core/init/service.go":          5,
	"internal/core/run/service.go":           1,
	"internal/core/skill/service.go":         2,
	"internal/core/skill/uninstall.go":       6,
	"internal/core/upgrade/handoff.go":       2,
	"internal/core/upgrade/platform_unix.go": 1,
	"internal/core/upgrade/selfreplace.go":   1,
	"internal/release/release.go":            2,
	"internal/serve/exportfs.go":             5,
	"internal/serve/exportmanifest.go":       3,

	"internal/hostsandbox/hold.go":        1,
	"internal/hostsandbox/hold_darwin.go": 1,
	"internal/hostsandbox/hold_linux.go":  1,
	"internal/noblock/open_unix.go":       2,
	"internal/readcommon/open.go":         1,
	"internal/readcommon/open_other.go":   1,
	"internal/readcommon/open_unix.go":    1,
	"internal/spend/mtd_open_other.go":    1,
	"internal/spend/mtd_open_unix.go":     1,
}

type sourceFile struct {
	tree *ast.File
	name string
}

func goSources(t *testing.T, tests bool) []sourceFile {
	t.Helper()
	root := filepath.Join("..", "..")
	var out []sourceFile
	for _, top := range []string{"cmd", "internal"} {
		for _, path := range goFiles(t, filepath.Join(root, top), tests) {
			out = append(out, parseSource(t, root, path))
		}
	}
	return out
}

func parseSource(t *testing.T, root, path string) sourceFile {
	t.Helper()
	tree, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		t.Fatal(err)
	}
	return sourceFile{tree: tree, name: filepath.ToSlash(rel)}
}

func goFiles(t *testing.T, dir string, tests bool) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == "testdata":
			return filepath.SkipDir
		case !d.IsDir() && strings.HasSuffix(path, ".go") && strings.HasSuffix(path, "_test.go") == tests:
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func packageDir(name string) string { return name[:strings.LastIndex(name, "/")] }

func within(name string, trees []string) bool {
	return slices.ContainsFunc(trees, func(tree string) bool { return strings.HasPrefix(name, tree+"/") })
}

func selector(expr ast.Expr) (x, name string, ok bool) {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return "", "", false
	}
	if ident, plain := sel.X.(*ast.Ident); plain {
		x = ident.Name
	}
	return x, sel.Sel.Name, true
}

func packageNames(files []sourceFile) map[string]string {
	out := map[string]string{}
	for _, file := range files {
		out[packageDir(file.name)] = file.tree.Name.Name
	}
	return out
}

func repoImports(file *ast.File, names map[string]string) map[string]bool {
	out := map[string]bool{}
	for _, spec := range file.Imports {
		dir, ours := strings.CutPrefix(strings.Trim(spec.Path.Value, `"`), modulePath)
		if !ours {
			continue
		}
		name := names[dir]
		if spec.Name != nil {
			name = spec.Name.Name
		}
		out[name] = true
	}
	return out
}

func mutations(node ast.Node, routed map[string]bool) int {
	if call, ok := node.(*ast.CallExpr); ok {
		return callMutations(call, routed)
	}
	if sel, ok := node.(*ast.SelectorExpr); ok {
		if x, name, _ := selector(sel); x == "os" && mutators[name] {
			return 1
		}
	}
	return 0
}

func callMutations(call *ast.CallExpr, routed map[string]bool) int {
	x, name, ok := selector(call.Fun)
	switch {
	case !ok || !mutators[name] || routed[x]:
		return 0
	case x != "os":
		return 1
	case inSystemTemp(name, call.Args):
		return -1
	}
	return 0
}

func inSystemTemp(name string, args []ast.Expr) bool {
	if name != "MkdirTemp" && name != "CreateTemp" {
		return false
	}
	lit, literal := args[0].(*ast.BasicLit)
	return literal && lit.Value == `""`
}

func uncheckedRoots(file *ast.File) int {
	n := 0
	ast.Inspect(file, func(node ast.Node) bool {
		if sel, ok := node.(*ast.SelectorExpr); ok {
			if x, name, _ := selector(sel); x == "os" && name == "OpenRoot" {
				n++
			}
		}
		return true
	})
	return n
}

func serviceSources(files []sourceFile) []sourceFile {
	return slices.DeleteFunc(slices.Clone(files), func(file sourceFile) bool {
		return within(file.name, storePrimitives) || within(file.name, unshippedTrees)
	})
}

func countMutations(files []sourceFile) map[string]int {
	got := map[string]int{}
	names := packageNames(files)
	for _, file := range serviceSources(files) {
		if n := fileMutations(file.tree, repoImports(file.tree, names)); n > 0 {
			got[file.name] = n + uncheckedRoots(file.tree)
		}
	}
	return got
}

func fileMutations(file *ast.File, routed map[string]bool) int {
	n := 0
	ast.Inspect(file, func(node ast.Node) bool {
		n += mutations(node, routed)
		return true
	})
	return n
}

func TestStoreMutationsGoThroughTheRule(t *testing.T) {
	got := countMutations(goSources(t, false))
	for _, name := range slices.Sorted(maps.Keys(got)) {
		if got[name] != directMutations[name] {
			t.Errorf("%s: %d direct filesystem mutation(s), %d allowed", name, got[name], directMutations[name])
		}
	}
	for name := range directMutations {
		if got[name] == 0 {
			t.Errorf("%s: allowed direct mutations but has none; drop its row", name)
		}
	}
}

func lockTakers(files []sourceFile) []string {
	var out []string
	for _, file := range serviceSources(files) {
		local := importName(file.tree, "internal/storelock", "storelock")
		for _, decl := range file.tree.Decls {
			if takesLock(decl, local) {
				out = append(out, packageDir(file.name)+"."+declName(decl))
			}
		}
	}
	return out
}

func importName(file *ast.File, dir, declared string) string {
	for _, spec := range file.Imports {
		if spec.Path.Value != `"`+modulePath+dir+`"` {
			continue
		}
		if spec.Name != nil {
			return spec.Name.Name
		}
		return declared
	}
	return ""
}

func takesLock(decl ast.Decl, local string) bool {
	found := false
	ast.Inspect(decl, func(node ast.Node) bool {
		expr, ok := node.(ast.Expr)
		if ok {
			x, name, sel := selector(expr)
			found = found || sel && local != "" && x == local && strings.HasPrefix(name, "Acquire")
		}
		return !found
	})
	return found
}

func declName(decl ast.Decl) string {
	if fn, ok := decl.(*ast.FuncDecl); ok {
		return fn.Name.Name
	}
	if gen, ok := decl.(*ast.GenDecl); ok {
		if spec, ok := gen.Specs[0].(*ast.ValueSpec); ok {
			return spec.Names[0].Name
		}
	}
	return fmt.Sprintf("%T", decl)
}

func primitiveWrites(files []sourceFile) []string {
	var out []string
	for _, file := range files {
		if within(file.name, storePrimitives) {
			out = append(out, exportedWrites(file)...)
		}
	}
	return out
}

func exportedWrites(file sourceFile) []string {
	var out []string
	for _, decl := range file.tree.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || !fn.Name.IsExported() {
			continue
		}
		if id := packageDir(file.name) + "." + methodName(fn); !readOnly[id] {
			out = append(out, id)
		}
	}
	return out
}

func methodName(fn *ast.FuncDecl) string {
	if fn.Recv == nil {
		return fn.Name.Name
	}
	return types.ExprString(fn.Recv.List[0].Type) + "_" + fn.Name.Name
}

func sweptNames(files []sourceFile) map[string]bool {
	out := map[string]bool{}
	for _, file := range files {
		local := importName(file.tree, "internal/testkit/linksweep", "linksweep")
		ast.Inspect(file.tree, func(node ast.Node) bool {
			if call, ok := node.(*ast.CallExpr); ok && local != "" {
				addSwept(out, call, local)
			}
			return true
		})
	}
	return out
}

func addSwept(out map[string]bool, call *ast.CallExpr, local string) {
	x, name, _ := selector(call.Fun)
	switch {
	case x != local:
	case name == "Run":
		addString(out, call.Args[1])
	case name == "RunAll":
		addKeys(out, call.Args[2])
	}
}

func addKeys(out map[string]bool, expr ast.Expr) {
	rows, ok := expr.(*ast.CompositeLit)
	if !ok {
		return
	}
	for _, elt := range rows.Elts {
		if pair, ok := elt.(*ast.KeyValueExpr); ok {
			addString(out, pair.Key)
		}
	}
}

func addString(out map[string]bool, expr ast.Expr) {
	if lit, ok := expr.(*ast.BasicLit); ok && lit.Kind == token.STRING {
		value, err := strconv.Unquote(lit.Value)
		out[value] = err == nil
	}
}

func TestEveryStoreWriterIsSwept(t *testing.T) {
	sources := goSources(t, false)
	writers := append(lockTakers(sources), primitiveWrites(sources)...)
	if len(writers) < len(storePrimitives) {
		t.Fatalf("found only %v: the scan lost the writers", writers)
	}
	for _, id := range writers {
		if _, ok := linksweep.Writers[id]; !ok {
			t.Errorf("%s writes a store and has no row in linksweep.Writers", id)
		}
	}
	swept := sweptNames(goSources(t, true))
	for id := range linksweep.Writers {
		checkRowRuns(t, id, swept)
	}
}

func checkRowRuns(t *testing.T, id string, swept map[string]bool) {
	t.Helper()
	if !swept[id] {
		t.Errorf("%s has a row in linksweep.Writers that no test runs", id)
	}
	dir := id[:strings.LastIndex(id, ".")]
	if _, err := os.Stat(filepath.Join("..", "..", filepath.FromSlash(dir))); err != nil {
		t.Errorf("%s names no package: %v", id, err)
	}
}
