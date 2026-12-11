package indexcore

import (
	"context"
	"fmt"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const blastKeySep = "\x00"

const (
	blastDepth       = 2
	blastDiffSuffix  = "/full.diff"
	blastHeadWarning = "» index: the PR head %s is not indexed here; querying HEAD"
	blastNoIndexWarn = "» index: no index for %s: symbol, caller, and test counts are unmeasured"
	blastNoInput     = "index blast-radius wants --pr <n> or --paths <path>"
	blastOneInput    = "index blast-radius wants one of --pr <n> or --paths <path>, not both"
	blastMissingDir  = "index blast-radius: no bundle at %s (run verdict fetch first)"
	blastMissingDiff = "index blast-radius: no %s/full.diff (run fetch first)"
	blastUnknownPath = "index blast-radius: %s is not a file at %s"
	blastEmptyPath   = "index blast-radius wants a repository path after --paths"
	blastCallerDepth = "index: %d caller(s) within depth %d (%d unresolved)"
	blastShowing     = "index: showing %d of %d %s (%d not shown; raise --limit up to %d)"
	blastNoSymbols   = "index: %d changed file(s), no indexed declarations at %s"
	blastSymbolsHead = "index: %d changed file(s), %d changed symbol(s) at %s"
	blastTestsHead   = "index: %d candidate test(s)"
	blastTestsCapped = "index: depth cap %d reached (%d candidate test(s) one import hop beyond)"
	blastPartnerHead = "index: %d co-change pair(s) over %d partner file(s)"
	blastHunkless    = "» index: %s changed with no line hunks; every declaration in the new path is a changed symbol"
	blastOwnerHead   = "index: ownership for %d changed path(s)"
	blastIndexAbsent = "index: no index for %s: symbol, caller, and test lists are unmeasured — run %s"
)

// BlastInput is the blast-radius query input.
type BlastInput struct {
	Pr    string
	Head  string
	Paths []string
}

// SymbolRow is one changed declaration.
type SymbolRow struct {
	Path string
	Name string
	Kind string
	Line int
}

// CallerRow is one caller reached from a changed symbol within the depth cap.
type CallerRow struct {
	Symbol     string
	Path       string
	Kind       string
	Resolution string
	Line       int
	Depth      int
}

// BlastPartnerRow is one path that moved with one changed path.
type BlastPartnerRow struct {
	Target  string
	Path    string
	Commits int
	Jaccard float64
}

// BlastCounts is the measured size of each list; the index-derived counts are
// nil when the index could not answer, never 0.
type BlastCounts struct {
	ChangedSymbols *int
	Callers        *int
	Unresolved     *int
	Tests          *int
	CoChanged      int
	Partners       int
	Owners         int
}

// BlastTruncated is the per-list truncation count: how many rows the limit hid.
type BlastTruncated struct {
	ChangedSymbols *int
	Callers        *int
	Tests          *int
	CoChanged      int
	Owners         int
}

// Blast is the blast-radius result: the input, the measured lists, and whether
// an index answered.
type Blast struct {
	Symbols        []SymbolRow
	Callers        []CallerRow
	Tests          []TestRow
	Partners       []BlastPartnerRow
	Owners         []Target
	DepthTruncated *int
	Truncated      BlastTruncated
	Input          BlastInput
	Counts         BlastCounts
	unresolved     int
	Indexed        bool
}

func checkBlastPaths(entries []treeEntry, paths []string, tree string) *core.RefusalError {
	for _, p := range paths {
		if _, ok := entryByPath(entries, p); !ok {
			return &core.RefusalError{
				Code: codeBadFlags, Message: core.Msgf(blastUnknownPath, p, tree),
			}
		}
	}
	return nil
}

type blastChange struct {
	path     string
	lines    []int
	all      bool
	hunkless bool
	binary   bool
}

type blastSymbol struct {
	key    string
	label  string
	origin string
	row    SymbolRow
	tgt    target
}

func (s *blastSymbol) reachedFrom() string {
	if s.origin != "" {
		return s.origin
	}
	return s.label
}

//nolint:revive // the query ladder is one resolution step per rule
func (st *state) blastRadius(ctx context.Context) (*Response, *core.RefusalError) {
	limit, ref := st.rowLimit(QueryBlastRadius)
	if ref != nil {
		return nil, ref
	}
	commits, minCount, ref := st.blastWindowBounds()
	if ref != nil {
		return nil, ref
	}
	input, changes, ref := st.blastInput(ctx)
	if ref != nil {
		return nil, ref
	}
	root := st.sourceRoot()
	st.trust = st.readTrust(ctx, root)
	t, key, commit, stale, ref := st.blastTree(ctx, root, input.Head)
	if ref != nil {
		return nil, ref
	}
	entries, ref := st.lsTree(ctx, root, key.tree)
	if ref != nil {
		return nil, ref
	}
	if st.req.Pr == "" {
		if ref := checkBlastPaths(entries, input.Paths, key.tree); ref != nil {
			return nil, ref
		}
	}
	var pkgs map[string]*packageInfo
	if t != nil {
		pkgs = packageMap(t)
	} else {
		st.warn(core.Msgf(blastNoIndexWarn, key.label()))
	}
	st.warnHunkless(changes)
	symbols := blastSymbols(pkgs, t, changes)
	callers, unresolved := blastCallers(pkgs, t, blastRoots(symbols))
	partners, ref := st.blastPartners(ctx, root, input.Paths, commits, minCount)
	if ref != nil {
		return nil, ref
	}
	owners, ref := st.blastOwners(ctx, root, entries, input.Paths)
	if ref != nil {
		return nil, ref
	}
	blast := &Blast{
		Input: input, Indexed: t != nil,
		Symbols: symbolRows(symbols), Callers: callers, Partners: partners, Owners: owners,
		unresolved: unresolved,
	}
	blast.Tests, blast.DepthTruncated = blastTests(t, symbols)
	return st.blastResponse(t, key, commit, stale, blast, limit), nil
}

func (st *state) warnHunkless(changes []blastChange) {
	for _, ch := range changes {
		if ch.hunkless {
			st.warn(core.Msgf(blastHunkless, ch.path))
		}
	}
}

func (st *state) blastWindowBounds() (int, int, *core.RefusalError) {
	commits, ref := boundedValue(QueryBlastRadius, "--commits", st.req.Commits,
		DefaultCoChangeCommits, MaxCommitWindow)
	if ref != nil {
		return 0, 0, ref
	}
	minCount, ref := boundedValue(QueryBlastRadius, "--min-count", st.req.MinCount,
		DefaultMinCount, MaxCommitWindow)
	if ref != nil {
		return 0, 0, ref
	}
	return commits, minCount, nil
}

func (st *state) blastInput(ctx context.Context) (BlastInput, []blastChange, *core.RefusalError) {
	if st.req.Pr != "" && len(st.req.Paths) > 0 {
		return BlastInput{}, nil, &core.RefusalError{Code: codeBadFlags, Message: blastOneInput}
	}
	if st.req.Pr == "" {
		return st.pathsInput()
	}
	return st.bundleInput(ctx)
}

func (st *state) pathsInput() (BlastInput, []blastChange, *core.RefusalError) {
	if len(st.req.Paths) == 0 {
		return BlastInput{}, nil, &core.RefusalError{Code: codeBadFlags, Message: blastNoInput}
	}
	seen := map[string]bool{}
	var paths []string
	for _, raw := range st.req.Paths {
		p := normalizePath(raw)
		if p == "" {
			return BlastInput{}, nil, &core.RefusalError{Code: codeBadFlags, Message: blastEmptyPath}
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		paths = append(paths, p)
	}
	slices.Sort(paths)
	changes := make([]blastChange, 0, len(paths))
	for _, p := range paths {
		changes = append(changes, blastChange{path: p, all: true})
	}
	return BlastInput{Paths: paths}, changes, nil
}

func (st *state) bundleInput(ctx context.Context) (BlastInput, []blastChange, *core.RefusalError) {
	if err := ctx.Err(); err != nil {
		return BlastInput{}, nil, &core.RefusalError{Code: "canceled", Message: "canceled before index completed"}
	}
	dir, ref := readcommon.ResolveBundleDir(st.sourceRoot(), st.req.Pr)
	if ref != nil {
		return BlastInput{}, nil, ref
	}
	if !readcommon.IsDir(dir) {
		return BlastInput{}, nil, &core.RefusalError{
			Code: "missing-bundle", Message: core.Msgf(blastMissingDir, dir),
		}
	}
	raw, err := os.ReadFile(dir + blastDiffSuffix)
	if err != nil {
		return BlastInput{}, nil, &core.RefusalError{
			Code: "missing-diff", Message: core.Msgf(blastMissingDiff, dir),
		}
	}
	changes := blastChanges(string(raw))
	paths := make([]string, 0, len(changes))
	for _, ch := range changes {
		paths = append(paths, ch.path)
	}
	return BlastInput{Pr: st.req.Pr, Head: readcommon.OpenBundle(dir).Head(), Paths: paths}, changes, nil
}

//nolint:revive // the tree selection ladder is one branch per rule
func (st *state) blastTree(
	ctx context.Context, root, head string,
) (*treeIndex, treeRef, string, bool, *core.RefusalError) {
	if at := strings.TrimSpace(st.req.At); at != "" {
		tree, commit, ref := st.queryRefAt(ctx, root, at)
		if ref != nil {
			return nil, treeRef{}, "", false, ref
		}
		t, ref := st.optionalTree(root, tree)
		if ref != nil {
			return nil, treeRef{}, "", false, ref
		}
		key := treeRef{tree: tree, at: at, from: st.req.From}
		return t, key, commit, st.warnStale(ctx, root, tree), nil
	}
	if head != "" && shaRe.MatchString(head) {
		t, tree, commit, ok, ref := st.bundleTree(ctx, root, head)
		if ref != nil {
			return nil, treeRef{}, "", false, ref
		}
		if ok {
			key := treeRef{tree: tree, at: head, from: st.req.From}
			return t, key, commit, st.headDiffers(ctx, root, tree), nil
		}
		st.warn(core.Msgf(blastHeadWarning, head))
	}
	tree, commit, ref := st.queryRefAt(ctx, root, impactHeadRef)
	if ref != nil {
		return nil, treeRef{}, "", false, ref
	}
	t, ref := st.optionalTree(root, tree)
	if ref != nil {
		return nil, treeRef{}, "", false, ref
	}
	key := treeRef{tree: tree, at: impactHeadRef, from: st.req.From}
	return t, key, commit, false, nil
}

func (st *state) bundleTree(
	ctx context.Context, root, head string,
) (*treeIndex, string, string, bool, *core.RefusalError) {
	tree, ref := st.resolveTree(ctx, root, head)
	if ref != nil {
		//nolint:nilerr // a head outside this clone is a fallback to HEAD, not a refusal
		return nil, "", "", false, nil
	}
	t, ref := st.optionalTree(root, tree)
	if ref != nil {
		return nil, "", "", false, ref
	}
	if t == nil {
		return nil, "", "", false, nil
	}
	commit, ref := st.resolveCommit(ctx, root, head)
	if ref != nil {
		commit = ""
	}
	return t, tree, commit, true, nil
}

func (st *state) optionalTree(root, tree string) (*treeIndex, *core.RefusalError) {
	t, ref := readTree(storePath(root), treeRef{tree: tree})
	if ref == nil {
		return t, nil
	}
	if ref.Code == codeMissingIndex {
		return nil, nil
	}
	return nil, ref
}

func (st *state) headDiffers(ctx context.Context, root, tree string) bool {
	head, ref := st.resolveTree(ctx, root, "HEAD")
	return ref == nil && head != tree
}

//nolint:revive // the change-to-declaration matrix reads as one pass
func blastSymbols(pkgs map[string]*packageInfo, t *treeIndex, changes []blastChange) []blastSymbol {
	if t == nil {
		return nil
	}
	var out []blastSymbol
	seen := map[string]bool{}
	for _, ch := range changes {
		f := findIndexedFile(t, ch.path)
		pkg, ok := indexedPackage(pkgs, f)
		if !ok {
			continue
		}
		for _, d := range changeDecls(f.Decls, ch) {
			key := f.Path + blastKeySep + strconv.Itoa(d.Line) + blastKeySep + d.Name
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, blastSymbol{
				row: SymbolRow{Path: f.Path, Name: d.Name, Kind: d.Kind, Line: d.Line},
				tgt: target{
					pkg: pkg, name: d.Name, kind: d.Kind, lang: fileLanguage(f), exported: d.Exported,
				},
				key: blastKey(pkg, d.Name), label: blastLabel(pkg, d.Name),
			})
		}
	}
	return out
}

func indexedPackage(pkgs map[string]*packageInfo, f *treeFile) (*packageInfo, bool) {
	if f == nil || f.Oversize || f.Error != "" {
		return nil, false
	}
	pkg := pkgs[path.Dir(f.Path)]
	return pkg, pkg != nil
}

func changeDecls(decls []decl, ch blastChange) []decl {
	if ch.all {
		return decls
	}
	var out []decl
	var last int
	for _, line := range ch.lines {
		if d, ok := enclosingDecl(decls, line); ok && (len(out) == 0 || d.Line != last) {
			out = append(out, d)
			last = d.Line
		}
	}
	return out
}

func enclosingDecl(decls []decl, line int) (decl, bool) {
	var found decl
	ok := false
	for _, d := range decls {
		if d.Line > line {
			continue
		}
		if !ok || d.Line > found.Line {
			found, ok = d, true
		}
	}
	return found, ok
}

func blastRoots(symbols []blastSymbol) []blastSymbol {
	var out []blastSymbol
	seen := map[string]bool{}
	for i := range symbols {
		sym := &symbols[i]
		if seen[sym.key] {
			continue
		}
		seen[sym.key] = true
		out = append(out, *sym)
	}
	return out
}

func blastKey(pkg *packageInfo, name string) string { return pkg.dir + blastKeySep + name }

func blastLabel(pkg *packageInfo, name string) string {
	if pkg.importPath != "" {
		return pkg.importPath + "." + name
	}
	if pkg.dir != "." {
		return pkg.dir + "." + name
	}
	return name
}

func symbolRows(symbols []blastSymbol) []SymbolRow {
	rows := make([]SymbolRow, 0, len(symbols))
	for i := range symbols {
		rows = append(rows, symbols[i].row)
	}
	return rows
}

func blastCallers(pkgs map[string]*packageInfo, t *treeIndex, roots []blastSymbol) ([]CallerRow, int) {
	if t == nil || len(roots) == 0 {
		return nil, 0
	}
	visited := make(map[string]bool, len(roots))
	for i := range roots {
		visited[roots[i].key] = true
	}
	hits := map[string]callerHit{}
	unresolved := 0
	frontier := roots
	for depth := 1; depth <= blastDepth && len(frontier) > 0; depth++ {
		var next []blastSymbol
		for i := range frontier {
			root := &frontier[i]
			res := queryCallers(pkgs, []target{root.tgt})
			unresolved += res.unresolved
			next = append(next, blastDepthRows(pkgs, t, hits, visited, root, res.rows, depth)...)
		}
		frontier = next
	}
	return callerRows(hits), unresolved
}

//nolint:revive // the record-and-expand matrix reads as one pass
func blastDepthRows(
	pkgs map[string]*packageInfo, t *treeIndex, hits map[string]callerHit,
	visited map[string]bool, root *blastSymbol, rows []Row, depth int,
) []blastSymbol {
	var next []blastSymbol
	for _, row := range rows {
		k := callerHitKey(depth, row)
		if _, seen := hits[k]; !seen {
			hits[k] = callerHit{symbol: root.reachedFrom(), row: row, depth: depth}
		}
		if depth >= blastDepth {
			continue
		}
		sym, ok := callerSymbol(pkgs, t, row)
		if !ok || visited[sym.key] {
			continue
		}
		visited[sym.key] = true
		sym.origin = root.reachedFrom()
		next = append(next, sym)
	}
	return next
}

type callerHit struct {
	symbol string
	row    Row
	depth  int
}

func callerHitKey(depth int, row Row) string {
	return strconv.Itoa(depth) + blastKeySep + row.Path + blastKeySep +
		fmt.Sprintf("%012d", row.Line) + blastKeySep + row.Kind + blastKeySep + row.Resolution
}

func callerSymbol(pkgs map[string]*packageInfo, t *treeIndex, row Row) (blastSymbol, bool) {
	f := findIndexedFile(t, row.Path)
	pkg, ok := indexedPackage(pkgs, f)
	if !ok {
		return blastSymbol{}, false
	}
	d, ok := enclosingDecl(f.Decls, row.Line)
	if !ok {
		return blastSymbol{}, false
	}
	return blastSymbol{
		row: SymbolRow{Path: f.Path, Name: d.Name, Kind: d.Kind, Line: d.Line},
		tgt: target{
			pkg: pkg, name: d.Name, kind: d.Kind, lang: fileLanguage(f), exported: d.Exported,
		},
		key: blastKey(pkg, d.Name), label: blastLabel(pkg, d.Name),
	}, true
}

func callerRows(hits map[string]callerHit) []CallerRow {
	keys := make([]string, 0, len(hits))
	for k := range hits {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	rows := make([]CallerRow, 0, len(keys))
	for _, k := range keys {
		hit := hits[k]
		rows = append(rows, CallerRow{
			Symbol: hit.symbol, Path: hit.row.Path, Kind: hit.row.Kind,
			Resolution: hit.row.Resolution, Line: hit.row.Line, Depth: hit.depth,
		})
	}
	return rows
}

func blastTests(t *treeIndex, symbols []blastSymbol) ([]TestRow, *int) {
	if t == nil {
		return nil, nil
	}
	g := newImportGraph(t)
	best := map[string]TestRow{}
	capped := map[string]bool{}
	for i := range symbols {
		collectSymbolTests(best, capped, t, g, &symbols[i])
	}
	rows := make([]TestRow, 0, len(best))
	for _, row := range best {
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b TestRow) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Via, b.Via)
	})
	return rows, new(len(capped))
}

func collectSymbolTests(best map[string]TestRow, capped map[string]bool, t *treeIndex, g *importGraph, sym *blastSymbol) {
	plan := &testPlan{
		path: sym.row.Path, dirs: []string{sym.tgt.pkg.dir}, lang: sym.tgt.lang,
		depth: DefaultDepth, targets: []target{sym.tgt},
	}
	walk := walkTestRows(t, plan, g)
	for _, row := range walk.rows {
		cur, seen := best[row.Path]
		if !seen || strongerTestRow(row, cur) {
			best[row.Path] = row
		}
	}
	for _, hidden := range walk.hidden {
		capped[hidden] = true
	}
}

func strongerTestRow(row, cur TestRow) bool {
	if a, b := viaRank(row.Via), viaRank(cur.Via); a != b {
		return a < b
	}
	return row.Depth < cur.Depth
}

const (
	rankSamePackage = iota
	rankReferences
	rankImportsModule
	rankTransitiveImport
)

func viaRank(via string) int {
	switch via {
	case viaSamePackage:
		return rankSamePackage
	case viaReferences:
		return rankReferences
	case viaImportsModule:
		return rankImportsModule
	default:
		return rankTransitiveImport
	}
}

func (st *state) blastPartners(
	ctx context.Context, root string, paths []string, commits, minCount int,
) ([]BlastPartnerRow, *core.RefusalError) {
	head, ref := st.resolveCommit(ctx, root, "HEAD")
	if ref != nil {
		return nil, ref
	}
	spec, ref := st.coChangeSpec(ctx, root, head)
	if ref != nil {
		return nil, ref
	}
	shallow := st.warnShallow(ctx, root)
	doc, ref := st.coChangeWindow(ctx, root, head, commits, spec, shallow)
	if ref != nil {
		return nil, ref
	}
	var out []BlastPartnerRow
	for _, p := range paths {
		rows, _ := coChangePartners(doc.Changes, p, minCount)
		for _, row := range rows {
			out = append(out, BlastPartnerRow{Target: p, Path: row.Path, Commits: row.Commits, Jaccard: row.Jaccard})
		}
	}
	return out, nil
}

func (st *state) blastOwners(
	ctx context.Context, root string, entries []treeEntry, paths []string,
) ([]Target, *core.RefusalError) {
	file, ref := st.readCodeowners(ctx, root, entries)
	if ref != nil {
		return nil, ref
	}
	out := make([]Target, 0, len(paths))
	for _, p := range paths {
		target := Target{Path: p}
		if file != nil {
			target.OwnersSource = file.source
			target.Owners = matchOwners(file.rules, p)
		}
		out = append(out, target)
	}
	if file != nil && file.unsupported > 0 {
		st.warn(core.Msgf(codeownersWarning, file.unsupported))
	}
	return out, nil
}

func (st *state) blastResponse(
	t *treeIndex, key treeRef, commit string, stale bool, blast *Blast, limit int,
) *Response {
	blast.Counts = blastCounts(blast, t)
	blast.Truncated = blastTruncated(blast, limit)
	st.blastHuman(blast, key)
	data := &Data{
		Kind: QueryBlastRadius, Tree: key.tree, Commit: commit, Stale: stale,
		Limit: limit, Blast: blast,
	}
	if blast.Indexed {
		cov := coverageOf(t)
		data.Files, data.Skipped = cov.files, cov.skipped
	}
	next := "read each candidate test before changing the code"
	if !blast.Indexed {
		next = "run " + key.buildStep() + ", then re-run"
	}
	return &Response{At: st.req.TimeUTC(), Next: next, Data: data}
}

func blastCounts(blast *Blast, t *treeIndex) BlastCounts {
	counts := BlastCounts{
		CoChanged: len(blast.Partners), Partners: partnerPaths(blast.Partners),
		Owners: len(blast.Owners),
	}
	if t == nil {
		return counts
	}
	counts.ChangedSymbols = new(len(blast.Symbols))
	counts.Callers = new(len(blast.Callers))
	counts.Unresolved = new(blast.unresolved)
	counts.Tests = new(len(blast.Tests))
	return counts
}

func partnerPaths(rows []BlastPartnerRow) int {
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		seen[row.Path] = true
	}
	return len(seen)
}

func blastTruncated(blast *Blast, limit int) BlastTruncated {
	var truncated BlastTruncated
	var hidden int
	blast.Symbols, hidden = firstRows(blast.Symbols, limit)
	if blast.Indexed {
		truncated.ChangedSymbols = new(hidden)
	}
	blast.Callers, hidden = firstRows(blast.Callers, limit)
	if blast.Indexed {
		truncated.Callers = new(hidden)
	}
	blast.Tests, hidden = firstRows(blast.Tests, limit)
	if blast.Indexed {
		truncated.Tests = new(hidden)
	}
	blast.Partners, truncated.CoChanged = firstRows(blast.Partners, limit)
	blast.Owners, truncated.Owners = firstRows(blast.Owners, limit)
	return truncated
}

func firstRows[T any](rows []T, limit int) ([]T, int) {
	if len(rows) <= limit {
		return rows, 0
	}
	return rows[:limit], len(rows) - limit
}

func (st *state) blastHuman(blast *Blast, key treeRef) {
	if !blast.Indexed {
		st.line(fmt.Sprintf(blastIndexAbsent, key.label(), key.buildStep()))
	} else {
		st.blastSymbolLines(blast, key.tree)
		st.blastCallerLines(blast)
		st.blastTestLines(blast)
	}
	st.blastPartnerLines(blast)
	st.blastOwnerLines(blast)
}

func (st *state) blastSymbolLines(blast *Blast, tree string) {
	if len(blast.Symbols) == 0 {
		st.line(fmt.Sprintf(blastNoSymbols, len(blast.Input.Paths), tree))
		return
	}
	st.line(fmt.Sprintf(blastSymbolsHead, len(blast.Input.Paths), *blast.Counts.ChangedSymbols, tree))
	for _, row := range blast.Symbols {
		st.line(fmt.Sprintf("%s:%d %s %s", quotePath(row.Path), row.Line, row.Kind, row.Name))
	}
	st.showingRow("changed symbols", len(blast.Symbols), *blast.Counts.ChangedSymbols,
		*blast.Truncated.ChangedSymbols)
}

func (st *state) blastCallerLines(blast *Blast) {
	st.line(fmt.Sprintf(blastCallerDepth, *blast.Counts.Callers, blastDepth, *blast.Counts.Unresolved))
	for _, row := range blast.Callers {
		st.line(fmt.Sprintf("%s:%d %s (%s, depth %d) %s", quotePath(row.Path), row.Line,
			row.Kind, row.Resolution, row.Depth, row.Symbol))
	}
	st.showingRow("callers", len(blast.Callers), *blast.Counts.Callers, *blast.Truncated.Callers)
}

func (st *state) blastTestLines(blast *Blast) {
	st.line(fmt.Sprintf(blastTestsHead, *blast.Counts.Tests))
	for _, row := range blast.Tests {
		st.line(testRowText(row))
	}
	st.showingRow("candidate tests", len(blast.Tests), *blast.Counts.Tests, *blast.Truncated.Tests)
	if n := *blast.DepthTruncated; n > 0 {
		st.line(fmt.Sprintf(blastTestsCapped, DefaultDepth, n))
	}
}

func (st *state) blastPartnerLines(blast *Blast) {
	st.line(fmt.Sprintf(blastPartnerHead, blast.Counts.CoChanged, blast.Counts.Partners))
	for _, row := range blast.Partners {
		st.line(fmt.Sprintf("%s (with %s, %d commit(s))", quotePath(row.Path),
			quotePath(row.Target), row.Commits))
	}
	st.showingRow("co-change pairs", len(blast.Partners), blast.Counts.CoChanged, blast.Truncated.CoChanged)
}

func (st *state) blastOwnerLines(blast *Blast) {
	st.line(fmt.Sprintf(blastOwnerHead, blast.Counts.Owners))
	for i := range blast.Owners {
		st.line(quotePath(blast.Owners[i].Path) + " " + blastOwnerText(&blast.Owners[i]))
	}
	st.showingRow("owner rows", len(blast.Owners), blast.Counts.Owners, blast.Truncated.Owners)
}

func (st *state) showingRow(what string, shown, total, truncated int) {
	if truncated > 0 {
		st.line(fmt.Sprintf(blastShowing, shown, total, what, truncated, MaxLimit))
	}
}

func blastOwnerText(t *Target) string {
	switch {
	case t.OwnersSource == "":
		return "no owners: no CODEOWNERS"
	case t.Owners == nil:
		return "no owner rule in " + t.OwnersSource
	case len(t.Owners) == 0:
		return "no owners: the last matching rule names none (" + t.OwnersSource + ")"
	default:
		return strings.Join(t.Owners, " ") + " (" + t.OwnersSource + ")"
	}
}
