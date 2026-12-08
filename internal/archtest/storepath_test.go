package archtest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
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

// storePrimitives are the packages that implement the store rule: every other
// package changes the filesystem through them.
var storePrimitives = []string{"internal/atomic", "internal/storelock", "internal/storepath"}

// unshippedTrees hold no code a verb runs against a repository.
var unshippedTrees = []string{
	"cmd/crossplatforms", "cmd/schemagen", "cmd/tsgen", "internal/archtest", "internal/core/corpus/corpustest",
	"internal/golden", "internal/readgolden", "internal/testenv", "internal/testkit",
}

// mutators name the calls that create, change, or remove a file.
var mutators = map[string]bool{
	"Create": true, "CreateTemp": true, "Link": true, "Mkdir": true, "MkdirAll": true, "MkdirTemp": true,
	"OpenFile": true, "Remove": true, "RemoveAll": true, "Rename": true, "Symlink": true, "Truncate": true,
	"WriteFile": true,
}

// directMutations counts, per file, the mutating calls that do not go through
// a primitive, each with why that is safe. A new one fails the guard: route it
// through internal/storepath or internal/atomic, or say here why its path
// cannot pass a linked store directory.
var directMutations = map[string]int{
	// Writes through an [os.Root] that storepath.OpenRoot opened, or that sits
	// on a directory the caller already asked the rule about.
	"internal/config/state.go":         1, // the state root, after the link walk
	"internal/core/fetch/context.go":   5,
	"internal/core/fix/promote.go":     3, // checks both components itself
	"internal/core/learn/lifecycle.go": 2,
	"internal/core/learn/propose.go":   1,
	"internal/core/pack/add.go":        10,
	"internal/core/run/supersede.go":   3,
	"internal/core/verify/receipt.go":  1,
	"internal/core/verify/share.go":    3,
	"internal/repro/repro.go":          2, // one is a read-only open

	// The journal and the joins log append in place, after a look at the file
	// and the directories above it.
	"internal/core/journal/journal.go": 1,
	"internal/kb/credit.go":            1,

	// Files inside a tree this process just made in a temp or snapshot
	// directory, whose parents storepath.MkdirAll created.
	"internal/contenttree/files.go":     4,
	"internal/contenttree/normalize.go": 1,
	"internal/contenttree/stage.go":     1,
	"internal/core/fetch/providers.go":  1,
	"internal/core/post/host_azure.go":  1,
	"internal/core/run/confine.go":      2,
	"internal/core/run/ephemeral.go":    1,
	"internal/core/run/logindb.go":      1,
	"internal/core/run/sandbox.go":      1,
	"internal/curlauth/curlauth.go":     1,
	"internal/drain/post.go":            1,
	"internal/egress/proxy.go":          1,

	// No repository store: the repository's CI files, and the operator's own
	// skill, export, shell profile, and install directories.
	"internal/core/init/service.go":          1,
	"internal/core/skill/service.go":         1,
	"internal/core/skill/uninstall.go":       4,
	"internal/core/upgrade/handoff.go":       2,
	"internal/core/upgrade/platform_unix.go": 1,
	"internal/core/upgrade/selfreplace.go":   1,
	"internal/release/release.go":            2,
	"internal/serve/exportfs.go":             4,
	"internal/serve/exportmanifest.go":       3,

	// Read-only opens.
	"internal/hostsandbox/hold.go":        1,
	"internal/hostsandbox/hold_darwin.go": 1,
	"internal/hostsandbox/hold_linux.go":  1,
	"internal/noblock/open_unix.go":       1,
	"internal/readcommon/open.go":         1,
	"internal/readcommon/open_other.go":   1,
	"internal/readcommon/open_unix.go":    1,
	"internal/spend/mtd_open_other.go":    1,
	"internal/spend/mtd_open_unix.go":     1,
}

type sourceFile struct {
	tree *ast.File
	name string // slash form, relative to the repository root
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

// goFiles lists the Go files below dir outside testdata: the test files, or
// the rest.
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

// packageDir is the directory part of a source file's name.
func packageDir(name string) string { return name[:strings.LastIndex(name, "/")] }

func within(name string, trees []string) bool {
	return slices.ContainsFunc(trees, func(tree string) bool { return strings.HasPrefix(name, tree+"/") })
}

// selector reports a `x.Name` expression, x being "" when it is not a plain
// identifier.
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

// packageNames maps each repository directory to the package it declares.
func packageNames(files []sourceFile) map[string]string {
	out := map[string]string{}
	for _, file := range files {
		out[packageDir(file.name)] = file.tree.Name.Name
	}
	return out
}

// repoImports are the local names a file gives repository packages: a call
// into one is counted where that package makes its own.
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

// directMutation reports a call that changes the filesystem without asking the
// store rule. A temp file in the system temp directory is in no store.
func directMutation(node ast.Node, routed map[string]bool) bool {
	call, ok := node.(*ast.CallExpr)
	if !ok {
		return false
	}
	x, name, ok := selector(call.Fun)
	if !ok || !mutators[name] || routed[x] {
		return false
	}
	if x == "os" && (name == "MkdirTemp" || name == "CreateTemp") {
		lit, literal := call.Args[0].(*ast.BasicLit)
		return !literal || lit.Value != `""`
	}
	return true
}

// serviceSources are the shipped files outside the primitives.
func serviceSources(files []sourceFile) []sourceFile {
	return slices.DeleteFunc(slices.Clone(files), func(file sourceFile) bool {
		return within(file.name, storePrimitives) || within(file.name, unshippedTrees)
	})
}

// countMutations counts each service file's direct mutations.
func countMutations(files []sourceFile) map[string]int {
	got := map[string]int{}
	names := packageNames(files)
	for _, file := range serviceSources(files) {
		routed := repoImports(file.tree, names)
		ast.Inspect(file.tree, func(node ast.Node) bool {
			if directMutation(node, routed) {
				got[file.name]++
			}
			return true
		})
	}
	return got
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

// lockTakers lists, as "<package directory>.<function>", every declaration that
// reaches for a store lock.
func lockTakers(files []sourceFile) []string {
	var out []string
	for _, file := range serviceSources(files) {
		for _, decl := range file.tree.Decls {
			if takesLock(decl) {
				out = append(out, packageDir(file.name)+"."+declName(decl))
			}
		}
	}
	return out
}

func takesLock(decl ast.Decl) bool {
	found := false
	ast.Inspect(decl, func(node ast.Node) bool {
		expr, ok := node.(ast.Expr)
		if ok {
			x, name, sel := selector(expr)
			found = found || sel && x == "storelock" && strings.HasPrefix(name, "Acquire")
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

// primitiveWrites lists the primitives' exported calls that change a file, so a
// new one needs a sweep row like any writer.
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
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.IsExported() && writes(fn.Name.Name) {
			out = append(out, packageDir(file.name)+"."+fn.Name.Name)
		}
	}
	return out
}

func writes(name string) bool {
	return slices.ContainsFunc([]string{"Acquire", "Create", "Mkdir", "OpenRoot", "Remove", "Write"},
		func(prefix string) bool { return strings.HasPrefix(name, prefix) })
}

// sweptNames collects the string literals of the test files that run the link
// sweep.
func sweptNames(files []sourceFile) map[string]bool {
	out := map[string]bool{}
	for _, file := range files {
		if runsSweep(file.tree) {
			collectStrings(file.tree, out)
		}
	}
	return out
}

func runsSweep(file *ast.File) bool {
	return slices.ContainsFunc(file.Imports, func(spec *ast.ImportSpec) bool {
		return spec.Path.Value == `"`+modulePath+`internal/testkit/linksweep"`
	})
}

func collectStrings(file *ast.File, out map[string]bool) {
	ast.Inspect(file, func(node ast.Node) bool {
		if lit, ok := node.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			value, err := strconv.Unquote(lit.Value)
			out[value] = err == nil
		}
		return true
	})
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

// checkRowRuns fails a row no test names, or one naming no package.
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
