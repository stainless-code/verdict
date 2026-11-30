package archtest

// Repository guard for unsafe's rule (4). A pointer converted to uintptr stays
// valid across a Win32 call only when the conversion is written in the argument
// list of a call the compiler treats specially: a syscall.Syscall function, or
// Proc.Call and LazyProc.Call through their //go:uintptrescapes directive.
// Converted on the way into a wrapper, or into a variable, the object can move
// while the kernel still holds its old address. That crashes only when a stack
// move lands in the window, so a green Windows run proves nothing and the shape
// is gated here, on every platform. Go reaches uintptr from a pointer only
// through unsafe.Pointer, so ruling on those conversions covers both shapes.

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// TestWindowsPointerArguments fails on every [unsafe.Pointer] conversion in a
// file Windows builds that is not a uintptr argument of a system call.
func TestWindowsPointerArguments(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	fset := token.NewFileSet()
	pinned := 0
	for _, path := range windowsBuiltFiles(t, root) {
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		inCall, loose := pointerConversions(file)
		pinned += inCall
		for _, pos := range loose {
			t.Errorf("%s: write uintptr(unsafe.Pointer(…)) directly in the argument list of Proc.Call, "+
				"LazyProc.Call, or a syscall.Syscall function (unsafe rule 4); a wrapper such as win32Call "+
				"or a variable does not keep the object in place", fset.Position(pos))
		}
	}
	if pinned == 0 {
		t.Fatal("no pointer argument found in any Windows build; the guard would pass vacuously")
	}
}

// TestWindowsPointerRule pins the checker itself on the shapes it must tell
// apart.
func TestWindowsPointerRule(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		body   string
		pinned int
		loose  int
	}{
		{name: "proc call", body: `proc.Call(h, uintptr(unsafe.Pointer(&x)))`, pinned: 1},
		{name: "syscall function", body: `syscall.SyscallN(addr, uintptr(unsafe.Pointer(&x)))`, pinned: 1},
		{name: "wrapper", body: `win32Call(proc, h, uintptr(unsafe.Pointer(&x)))`, loose: 1},
		{name: "stored uintptr", body: `p := uintptr(unsafe.Pointer(&x)); proc.Call(p)`, loose: 1},
		{name: "stored pointer", body: `p := unsafe.Pointer(&x); win32Call(proc, uintptr(p))`, loose: 1},
		{name: "parenthesized type", body: `win32Call(proc, uintptr((unsafe.Pointer)(&x)))`, loose: 1},
		{name: "helper inside a proc call", body: `proc.Call(address(unsafe.Pointer(&x)))`, loose: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkPointerRule(t, tc.body, tc.pinned, tc.loose)
		})
	}
}

// checkPointerRule grades the checker on one function body.
func checkPointerRule(t *testing.T, body string, wantPinned, wantLoose int) {
	t.Helper()
	src := "package p\nfunc f() { " + body + " }\n"
	file, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	pinned, loose := pointerConversions(file)
	if pinned != wantPinned || len(loose) != wantLoose {
		t.Errorf("%s: pinned %d, loose %d; want pinned %d, loose %d",
			body, pinned, len(loose), wantPinned, wantLoose)
	}
}

// pointerConversions counts the [unsafe.Pointer] conversions of file that are
// uintptr arguments of a system call and returns the position of every other
// one. The check is syntactic: any method named Call passes for a proc's.
func pointerConversions(file *ast.File) (pinned int, loose []token.Pos) {
	inCall := map[ast.Expr]bool{}
	// A call is listed before the calls in its arguments, so inCall is filled
	// by the time a conversion is ruled on.
	for _, call := range callsOf(file) {
		for _, operand := range systemCallOperands(call) {
			inCall[operand] = true
		}
		switch {
		case !isUnsafePointer(call):
		case inCall[call]:
			pinned++
		default:
			loose = append(loose, call.Pos())
		}
	}
	return pinned, loose
}

// callsOf lists the calls of file in source preorder.
func callsOf(file *ast.File) []*ast.CallExpr {
	var calls []*ast.CallExpr
	ast.Inspect(file, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			calls = append(calls, call)
		}
		return true
	})
	return calls
}

// systemCallOperands returns what a system call's arguments convert to uintptr.
func systemCallOperands(call *ast.CallExpr) []ast.Expr {
	if !isSystemCall(call) {
		return nil
	}
	var operands []ast.Expr
	for _, arg := range call.Args {
		if operand, ok := uintptrOperand(arg); ok {
			operands = append(operands, operand)
		}
	}
	return operands
}

// isSystemCall reports a call whose argument list satisfies rule (4).
func isSystemCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return sel.Sel.Name == "Call" || ok && pkg.Name == "syscall" && strings.HasPrefix(sel.Sel.Name, "Syscall")
}

// uintptrOperand returns x when expr is exactly uintptr(x).
func uintptrOperand(expr ast.Expr) (ast.Expr, bool) {
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return nil, false
	}
	fn, ok := call.Fun.(*ast.Ident)
	if !ok || fn.Name != "uintptr" {
		return nil, false
	}
	return call.Args[0], true
}

func isUnsafePointer(call *ast.CallExpr) bool {
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Pointer" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "unsafe"
}

// windowsBuiltFiles lists every Go file of the repository, tests included, that
// a Windows build compiles.
func windowsBuiltFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	if err := filepath.WalkDir(root, collectWindowsBuilt(root, &files)); err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return files
}

// collectWindowsBuilt appends the Windows-built Go files below root to files,
// leaving dot directories and the trees skipSourceDir names unread.
func collectWindowsBuilt(root string, files *[]string) fs.WalkDirFunc {
	return func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir() && path != root && strings.HasPrefix(entry.Name(), "."):
			return filepath.SkipDir
		case entry.IsDir():
			return skipSourceDir(entry.Name())
		case strings.HasSuffix(entry.Name(), ".go") && matchesWindows(filepath.Dir(path), entry.Name()):
			*files = append(*files, path)
		}
		return nil
	}
}

// matchesWindows asks the build system whether dir/name compiles for either
// shipped Windows architecture.
func matchesWindows(dir, name string) bool {
	for _, goarch := range []string{"amd64", "arm64"} {
		ctxt := build.Default
		ctxt.GOOS = "windows"
		ctxt.GOARCH = goarch
		ok, err := ctxt.MatchFile(dir, name)
		if err == nil && ok {
			return true
		}
	}
	return false
}
