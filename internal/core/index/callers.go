package indexcore

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
)

type packageInfo struct {
	dir        string
	importPath string
	files      []*treeFile
}

type callerResults struct {
	rows       []Row
	unresolved int
}

type coverage struct {
	files   int
	skipped int
}

func (st *state) callers(ctx context.Context) (*Response, *core.RefusalError) {
	limit, ref := st.rowLimit(QueryCallers)
	if ref != nil {
		return nil, ref
	}
	root := st.sourceRoot()
	st.trust = st.readTrust(ctx, root)
	tree, commit, ref := st.queryRef(ctx, root)
	if ref != nil {
		return nil, ref
	}
	store := storePath(root)
	t, ref := readTree(store, treeRef{tree: tree, at: st.queryAt(), from: st.req.From})
	if ref != nil {
		return nil, ref
	}
	stale := st.warnStale(ctx, root, tree)
	pkgs := packageMap(t)
	targets, ref := resolveTargets(pkgs, st.req.Symbol)
	if ref != nil {
		return nil, ref
	}
	results := queryCallers(pkgs, targets)
	return st.callersResponse(t, commit, stale, results, limit), nil
}

func (st *state) queryRef(ctx context.Context, root string) (string, string, *core.RefusalError) {
	return st.queryRefAt(ctx, root, st.queryAt())
}

func (st *state) queryAt() string {
	if at := st.req.At; at != "" {
		return at
	}
	return impactHeadRef
}

func (st *state) queryRefAt(ctx context.Context, root, at string) (string, string, *core.RefusalError) {
	tree, ref := st.resolveTree(ctx, root, at)
	if ref != nil {
		return "", "", ref
	}
	commit, ref := st.resolveCommit(ctx, root, at)
	if ref != nil {
		if !shaRe.MatchString(at) {
			return "", "", ref
		}
		commit = ""
	}
	return tree, commit, nil
}

func (st *state) warnStale(ctx context.Context, root, tree string) bool {
	head, ref := st.resolveTree(ctx, root, "HEAD")
	if ref != nil || head == tree {
		return false
	}
	st.warn(core.Msgf("» index: built for %s, HEAD is %s", tree, head))
	return true
}

func packageMap(t *treeIndex) map[string]*packageInfo {
	pkgs := make(map[string]*packageInfo)
	for i := range t.Files {
		addPackageFile(pkgs, t, &t.Files[i])
	}
	return pkgs
}

func addPackageFile(pkgs map[string]*packageInfo, t *treeIndex, f *treeFile) {
	if f.Oversize || f.Error != "" {
		return
	}
	dir := path.Dir(f.Path)
	pkg := pkgs[dir]
	if pkg == nil {
		pkg = &packageInfo{dir: dir}
		pkg.importPath = importPathOf(t.Module, dir)
		pkgs[dir] = pkg
	}
	pkg.files = append(pkg.files, f)
}

func importPathOf(module, dir string) string {
	switch {
	case module == "":
		return dir
	case dir == ".":
		return module
	default:
		return module + "/" + dir
	}
}

type target struct {
	pkg      *packageInfo
	name     string
	kind     string
	lang     language
	exported bool
}

//nolint:revive // the query resolution matrix reads as one block
func resolveTargets(pkgs map[string]*packageInfo, symbol string) ([]target, *core.RefusalError) {
	symbol = strings.TrimSpace(symbol)
	if symbol == "" {
		return nil, &core.RefusalError{Code: codeBadFlags, Message: "index callers wants one symbol"}
	}
	qualifier, name := splitSymbol(symbol)
	if name == "" {
		return nil, &core.RefusalError{Code: codeBadFlags, Message: "index callers wants a symbol name after the package qualifier"}
	}
	dirs := sortedDirs(pkgs)
	wanted := dirs
	if qualifier != "" {
		var ref *core.RefusalError
		wanted, ref = matchingPackages(pkgs, dirs, qualifier)
		if ref != nil {
			return nil, ref
		}
	}
	var targets []target
	for _, dir := range wanted {
		pkg := pkgs[dir]
		for _, f := range pkg.files {
			for _, d := range f.Decls {
				if d.Name == name {
					targets = append(targets, target{
						pkg: pkg, name: name, kind: d.Kind, lang: fileLanguage(f), exported: d.Exported,
					})
				}
			}
		}
	}
	return targets, nil
}

func splitSymbol(symbol string) (string, string) {
	if qualifier, name, ok := strings.CutLast(symbol, "."); ok {
		return qualifier, name
	}
	return "", symbol
}

func sortedDirs(pkgs map[string]*packageInfo) []string {
	dirs := make([]string, 0, len(pkgs))
	for dir := range pkgs {
		dirs = append(dirs, dir)
	}
	slices.Sort(dirs)
	return dirs
}

func matchingPackages(pkgs map[string]*packageInfo, dirs []string, qualifier string) ([]string, *core.RefusalError) {
	var exact []string
	var byBase []string
	for _, dir := range dirs {
		pkg := pkgs[dir]
		switch {
		case dir == qualifier, pkg.importPath == qualifier:
			exact = append(exact, dir)
		case pkg.importPath != "" && strings.HasSuffix(pkg.importPath, "/"+qualifier):
			byBase = append(byBase, dir)
		}
	}
	if len(exact) > 0 {
		return exact, nil
	}
	if len(byBase) == 1 {
		return byBase, nil
	}
	if len(byBase) > 1 {
		return nil, &core.RefusalError{Code: codeBadFlags, Message: core.Msgf("package qualifier %s is ambiguous", qualifier)}
	}
	return nil, &core.RefusalError{
		Code:    codeBadFlags,
		Message: core.Msgf("package qualifier %s matches no package directory or import path", qualifier),
	}
}

func queryCallers(pkgs map[string]*packageInfo, targets []target) callerResults {
	var out callerResults
	seen := map[Row]bool{}
	seenUnresolved := map[referenceSite]bool{}
	dirs := sortedDirs(pkgs)
	for _, tgt := range targets {
		for _, dir := range dirs {
			pkg := pkgs[dir]
			for _, f := range pkg.files {
				collectFileRefs(&out, seen, seenUnresolved, tgt, pkg.dir == tgt.pkg.dir, f)
			}
		}
	}
	sortRows(out.rows)
	return out
}

type referenceSite struct {
	path string
	line int
	col  int
}

//nolint:revive // the query resolution matrix reads as one block
func collectFileRefs(out *callerResults, seen map[Row]bool, seenUnresolved map[referenceSite]bool, tgt target, same bool, f *treeFile) {
	for _, r := range f.Refs {
		if r.Name != tgt.name {
			continue
		}
		row, matched := resolveRef(tgt, same, f, r)
		if !matched {
			continue
		}
		if row.Resolution == resolutionUnresolved {
			site := referenceSite{path: f.Path, line: r.Line, col: r.Col}
			if !seenUnresolved[site] {
				seenUnresolved[site] = true
				out.unresolved++
			}
			continue
		}
		row.Language = string(fileLanguage(f))
		if !seen[row] {
			seen[row] = true
			out.rows = append(out.rows, row)
		}
	}
}

func sortRows(rows []Row) {
	slices.SortFunc(rows, func(a, b Row) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		if a.Line != b.Line {
			return a.Line - b.Line
		}
		return strings.Compare(a.Kind, b.Kind)
	})
}

func resolveRef(tgt target, samePkg bool, f *treeFile, r ref) (Row, bool) {
	lang := fileLanguage(f)
	if !lang.sameFamily(tgt.lang) {
		return Row{}, false
	}
	if lang != langGo {
		return resolveScannedRef(lang, tgt, samePkg, f, r)
	}
	return resolveGoRef(tgt, samePkg, f, r)
}

func resolveGoRef(tgt target, samePkg bool, f *treeFile, r ref) (Row, bool) {
	if !r.Selector {
		return resolveBareRef(samePkg, f, r)
	}
	if r.Qualifier == "" {
		return resolveValueSelector(tgt, samePkg, r)
	}
	return resolveQualifiedRef(tgt, f, r)
}

func resolveValueSelector(tgt target, samePkg bool, r ref) (Row, bool) {
	if !samePkg && (tgt.kind != wordMethod || !tgt.exported) {
		return Row{}, false
	}
	if r.Unresolved || r.Kind == KindMethod {
		return Row{Resolution: resolutionUnresolved}, true
	}
	return Row{}, false
}

func resolveScannedRef(lang language, tgt target, samePkg bool, f *treeFile, r ref) (Row, bool) {
	if !samePkg {
		return Row{}, false
	}
	if lang.family() == langPython && !pySiteNamesDecl(r, tgt.kind, importedQualifier(f, r)) {
		return Row{}, false
	}
	if lang.family() == langTypeScript && !tsSiteNamesDecl(r, tgt.kind, importedQualifier(f, r)) {
		return Row{}, false
	}
	return Row{Path: f.Path, Line: r.Line, Kind: r.Kind, Resolution: resolutionLexical}, true
}

func pySiteNamesDecl(site ref, decl string, imported bool) bool {
	if site.Kind == KindMethod {
		return decl == KindMethod || decl == wordType || (decl == wordFunc && imported)
	}
	return decl != KindMethod
}

func tsSiteNamesDecl(site ref, decl string, imported bool) bool {
	if site.Kind == KindMethod {
		return decl == KindMethod || decl == wordType || (decl == wordFunc && imported)
	}
	return decl != KindMethod
}

func importedQualifier(f *treeFile, site ref) bool {
	if site.Qualifier == "" {
		return false
	}
	for _, imp := range f.Imports {
		if imp.Name == site.Qualifier {
			return true
		}
	}
	return false
}

func resolveBareRef(samePkg bool, f *treeFile, r ref) (Row, bool) {
	if !samePkg {
		return Row{}, false
	}
	if r.Unresolved || r.Kind == KindMethod {
		return Row{Resolution: resolutionUnresolved}, true
	}
	return Row{Path: f.Path, Line: r.Line, Kind: r.Kind, Resolution: resolutionExact}, true
}

func resolveQualifiedRef(tgt target, f *treeFile, r ref) (Row, bool) {
	ipath, ok := importPathFor(&shard{Imports: f.Imports}, r.Qualifier)
	if !ok || ipath != tgt.pkg.importPath || !tgt.exported {
		return Row{}, false
	}
	if r.Unresolved {
		return Row{Resolution: resolutionUnresolved}, true
	}
	return Row{Path: f.Path, Line: r.Line, Kind: r.Kind, Resolution: resolutionLexical}, true
}

func (st *state) callersResponse(t *treeIndex, commit string, stale bool, results callerResults, limit int) *Response {
	rows := results.rows
	truncated := 0
	if len(rows) > limit {
		truncated = len(rows) - limit
		rows = rows[:limit]
	}
	cov := coverageOf(t)
	symbol := st.req.Symbol
	if results.rows == nil && results.unresolved == 0 {
		st.line("index: no callers of " + symbol + " at " + t.Tree)
		return st.callerData(t, commit, stale, cov, results, rows, truncated, limit)
	}
	st.line(fmt.Sprintf("index: %d caller(s) of %s at %s (%d unresolved)", len(results.rows), symbol, t.Tree, results.unresolved))
	for _, row := range rows {
		st.line(fmt.Sprintf("%s:%d %s (%s)", quotePath(row.Path), row.Line, row.Kind, row.Resolution))
	}
	if truncated > 0 {
		st.line(fmt.Sprintf("index: showing %d of %d callers (%d not shown; raise --limit up to %d)",
			len(rows), len(results.rows), truncated, MaxLimit))
	}
	return st.callerData(t, commit, stale, cov, results, rows, truncated, limit)
}

func (st *state) callerData(
	t *treeIndex, commit string, stale bool, cov coverage, results callerResults,
	rows []Row, truncated, limit int,
) *Response {
	next := "narrow the query to one package, or raise --limit"
	if len(results.rows) == 0 {
		next = "run verdict index build when the tree changes"
	}
	return &Response{
		At:   st.req.TimeUTC(),
		Next: next,
		Data: &Data{
			Kind: QueryCallers, Symbol: st.req.Symbol, Tree: t.Tree, Commit: commit,
			Stale: stale, Built: true, Files: cov.files, Skipped: cov.skipped,
			Callers: len(results.rows), Unresolved: results.unresolved,
			Rows: rows, Truncated: truncated, Limit: limit,
		},
	}
}

func languageCounts(t *treeIndex) []LangRow {
	counts := map[string]int{}
	for i := range t.Files {
		if !indexedFile(&t.Files[i]) {
			continue
		}
		counts[t.Files[i].Language]++
	}
	rows := make([]LangRow, 0, len(counts))
	for name, files := range counts {
		rows = append(rows, LangRow{Language: name, Files: files})
	}
	slices.SortFunc(rows, func(a, b LangRow) int {
		if c := strings.Compare(a.Language, b.Language); c != 0 {
			return c
		}
		return a.Files - b.Files
	})
	return rows
}

func coverageOf(t *treeIndex) coverage {
	var cov coverage
	for i := range t.Files {
		if !indexedFile(&t.Files[i]) {
			cov.skipped++
			continue
		}
		cov.files++
	}
	return cov
}
