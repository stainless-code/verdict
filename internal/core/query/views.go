package query

import (
	"context"
	"fmt"

	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/jq"
)

// The serveData key vocabulary, shared by every composed view.
const (
	keyRoot         = "root"
	keyBundle       = "bundle"
	keyDir          = "dir"
	keyRepo         = "repo"
	keyPr           = "pr"
	keyModel        = "model"
	keyHead         = "head"
	keyOpen         = "open"
	keyDeferred     = "deferred"
	keyAddressed    = "addressed"
	keyTerminal     = "terminal"
	keyPartial      = "partial"
	keySources      = "sources"
	keyErrors       = "errors"
	keyRows         = "rows"
	keyCounts       = "counts"
	keyReport       = "report"
	keyGate         = "gate"
	keyThreads      = "threads"
	keyArtifacts    = "artifacts"
	keyInputTokens  = "input_tokens"
	keyOutputTokens = "output_tokens"
)

// notFoundError is the layer's sentinel for a root or bundle outside the
// served set; the transport maps it to 404.
type notFoundError struct{}

// Error renders the sentinel.
func (notFoundError) Error() string { return "not found" }

// ErrNotFound addresses a root or bundle outside the served set.
var ErrNotFound error = notFoundError{}

// Health reports the version, served roots, watcher settings, cache size, and
// read-only posture.
func (l *Layer) Health(_ context.Context) *View {
	view := l.newView()
	roots := make([]any, 0, len(l.roots))
	for _, root := range l.roots {
		names, cut, _ := l.listBundles(root)
		roots = append(roots, core.ScanCut(cut, len(names)).Apply(jq.NewObj("id", root.ID, "path", root.Path, "bundles", len(names))))
	}
	watch := !l.noWatch
	interval := l.interval.String()
	if l.noWatch {
		interval = "0s"
	}
	view.Data = jq.NewObj(
		"version", l.version,
		"roots", roots,
		"watch", watch,
		"interval", interval,
		"cache", jq.NewObj("entries", l.cacheEntries()),
		"read_only", true,
		"discovery", l.discoveryWire(),
		keyPartial, false,
		keySources, []any{},
		keyErrors, []any{},
	)
	core.ScanCut(l.discovery.Truncated, len(roots)).Apply(view.Data)
	return view
}

// Roots lists the discovered roots with their bundle counts and scan state.
func (l *Layer) Roots(_ context.Context) *View {
	view := l.newView()
	roots := make([]any, 0, len(l.roots))
	var errs []ErrRow
	truncated := false
	for _, root := range l.roots {
		names, cut, lerrs := l.listBundles(root)
		errs = append(errs, lerrs...)
		truncated = truncated || cut
		roots = append(roots, jq.NewObj("id", root.ID, "path", root.Path, "bundles", len(names)))
	}
	if truncated {
		view.Warnings = append(view.Warnings,
			l.prefixed(fmt.Sprintf("bundle cap %d reached; a root listing is truncated", l.maxBundles)))
	}
	view.Data = jq.NewObj(
		"roots", roots,
		"skipped", jq.NewObj("symlinks", l.discovery.Symlinks, "gitignore_patterns", l.discovery.SkippedPatterns),
		"discovery", l.discoveryWire(),
		keyPartial, truncated || l.discovery.Truncated || len(errs) > 0,
		keySources, []any{},
		keyErrors, errorsWire(errs),
	)
	if truncated || l.discovery.Truncated {
		core.ScanCut(true, len(roots)).Apply(view.Data)
	}
	view.Errors = errs
	view.Warnings = append(view.Warnings, l.discovery.Warnings...)
	return view
}

func (l *Layer) discoveryWire() *jq.Obj {
	stamp := ""
	if !l.discovery.ScannedAt.IsZero() {
		stamp = core.NowUTC(l.discovery.ScannedAt)
	}
	return jq.NewObj("cached", l.discovery.Cached, "scanned_at", stamp)
}

// totals is the portfolio rollup /v1/bundles publishes.
type totals struct {
	bundles   int
	open      int
	deferred  int
	addressed int
	terminal  int
}

// add folds one readable bundle into the portfolio.
func (t *totals) add(resp *reportcore.Response) {
	t.bundles++
	t.open += resp.Data.Verdict.Open
	t.deferred += resp.Data.Verdict.Deferred
	t.addressed += resp.Data.Verdict.Addressed
	t.terminal += resp.Data.Verdict.Terminal
}

// addTotals folds another root's rollup into the portfolio.
func (t *totals) addTotals(other totals) {
	t.bundles += other.bundles
	t.open += other.open
	t.deferred += other.deferred
	t.addressed += other.addressed
	t.terminal += other.terminal
}

// wire renders the portfolio in the published key order.
func (t *totals) wire() *jq.Obj {
	return jq.NewObj(
		"bundles", t.bundles,
		"open", t.open,
		"deferred", t.deferred,
		"addressed", t.addressed,
		"terminal", t.terminal,
	)
}

// Bundles lists every bundle under the served roots, one composed row each.
// A bundle that refuses keeps its row with null counts and an errors[] entry;
// any total over the set is then null, never a silently smaller sum.
func (l *Layer) Bundles(ctx context.Context, pattern string) (*View, error) {
	view := l.newView()
	view.Warnings = append(view.Warnings, l.discovery.Warnings...)
	rows, errs, sum, partial := l.collectRows(ctx, pattern, view)
	rootID := ""
	if len(l.roots) == 1 {
		rootID = l.roots[0].ID
	}
	data := jq.NewObj(
		keyRoot, rootID,
		keyRows, rows,
	)
	if partial {
		data.Set(keyCounts, nil)
	} else {
		data.Set(keyCounts, sum.wire())
	}
	data.Set(keyPartial, partial)
	data.Set("discovery", l.discoveryWire())
	data.Set(keySources, sourcesWire(view.Sources))
	data.Set(keyErrors, errorsWire(errs))
	if ctx.Err() != nil {
		view.Truncation = core.ResultCut("time_budget", 0, nil, nil)
	}
	if view.Truncation != nil {
		view.Truncation.Returned = len(rows)
		view.Truncation.Apply(data)
	}
	view.Data = data
	view.Errors = errs
	return view, nil
}

// collectRows folds every root's listing into the inbox view. A canceled
// request stops at the next root boundary and reports partial, so its totals
// are null rather than a silently smaller sum.
func (l *Layer) collectRows(
	ctx context.Context, pattern string, view *View,
) ([]any, []ErrRow, totals, bool) {
	var rows []any
	var errs []ErrRow
	var sum totals
	partial := l.discovery.Truncated
	if partial {
		view.Truncation = core.ScanCut(true, 0)
	}
	for _, root := range l.roots {
		if ctx.Err() != nil {
			break
		}
		rootRows, rootErrs, rootSum, rootPartial := l.foldRoot(ctx, root, pattern, view)
		rows = append(rows, rootRows...)
		errs = append(errs, rootErrs...)
		sum.addTotals(rootSum)
		partial = partial || rootPartial
	}
	return rows, errs, sum, partial || ctx.Err() != nil
}

// foldRoot folds one root's listing into the inbox view and reports whether
// that root left the view partial.
func (l *Layer) foldRoot(ctx context.Context, root Root, pattern string, view *View) ([]any, []ErrRow, totals, bool) {
	rows, rootErrs, sum, sources, inv, cut, listErrs := l.collectRoot(ctx, root, pattern)
	errs := append(append([]ErrRow{}, listErrs...), rootErrs...)
	view.Sources = mergeSources(view.Sources, sources)
	if cut {
		view.Truncation = core.ScanCut(true, 0)
		view.Warnings = append(view.Warnings,
			l.prefixed(fmt.Sprintf("bundle cap %d reached under %s; listing truncated", l.maxBundles, root.Path)))
	}
	if inv.cut {
		view.Truncation = core.ScanCut(true, 0)
		view.Warnings = append(view.Warnings, l.inventoryWarning(root.Path))
	}
	view.Warnings = append(view.Warnings, inv.notes...)
	return rows, errs, sum, cut || inv.cut || len(errs) > 0
}

// collectRoot lists and composes one root's bundles.
func (l *Layer) collectRoot(
	ctx context.Context, root Root, pattern string,
) ([]any, []ErrRow, totals, []Source, inventoryReport, bool, []ErrRow) {
	names, truncated, listErrs := l.listBundles(root)
	rows, errs, sum, sources, inv := l.composeRows(ctx, root, names, pattern)
	return rows, errs, sum, sources, inv, truncated, listErrs
}

// composeRows composes the matching bundles of one root, stopping when the
// request is canceled: nothing reads a response the client stopped waiting for.
func (l *Layer) composeRows(
	ctx context.Context, root Root, names []string, pattern string,
) (rows []any, errs []ErrRow, sum totals, sources []Source, inv inventoryReport) {
	var folded listing
	known := bundleSet(names)
	for _, bundle := range names {
		if ctx.Err() != nil {
			break
		}
		if item, ok := l.collectBundle(ctx, root, bundle, known, pattern); ok {
			folded.add(&item)
		}
	}
	return folded.rows, folded.errs, folded.sum, folded.sources, folded.inv
}

// listing is one root's folded rows and what they contributed to the view.
type listing struct {
	rows    []any
	errs    []ErrRow
	sources []Source
	inv     inventoryReport
	sum     totals
}

// add records one composed row: a refused row keeps its errors and stays out
// of the totals.
func (l *listing) add(item *bundleItem) {
	l.rows = append(l.rows, item.row)
	l.sources = mergeSources(l.sources, item.inv.sources)
	l.inv.cut = l.inv.cut || item.inv.cut
	l.inv.notes = append(l.inv.notes, item.inv.notes...)
	if len(item.errs) > 0 {
		l.errs = append(l.errs, item.errs...)
		return
	}
	l.sum.add(item.resp)
}

// bundleItem is one composed inbox row and what it folded into the view.
type bundleItem struct {
	row  any
	resp *reportcore.Response
	errs []ErrRow
	inv  inventoryReport
}

// collectBundle composes one row; ok is false only for a name the listing
// raced away or the filter excluded.
func (l *Layer) collectBundle(
	ctx context.Context, root Root, bundle string, names map[string]bool, pattern string,
) (bundleItem, bool) {
	if pattern != "" && !BundleMatches(pattern, bundle) {
		return bundleItem{}, false
	}
	row, resp, rowErrs, inv := l.row(ctx, root, bundle, names)
	if row == nil {
		return bundleItem{}, false
	}
	return bundleItem{row: row, resp: resp, errs: rowErrs, inv: inv}, true
}

// row composes one inbox row: the report service's counts plus the post
// receipt's model name, or null counts and an error row when the bundle
// refuses.
func (l *Layer) row(
	ctx context.Context, root Root, bundle string, names map[string]bool,
) (any, *reportcore.Response, []ErrRow, inventoryReport) {
	dir, ok, ref := l.resolveAmong(root, bundle, names)
	if ref != nil {
		row := jq.NewObj(
			keyRoot, root.ID, keyBundle, bundle, keyDir, bundleDir(bundle),
			keyRepo, "", keyPr, numericPr(bundle), keyModel, nil,
			keyHead, nil, keyOpen, nil, keyDeferred, nil, keyAddressed, nil, keyTerminal, nil,
		)
		return row, nil, []ErrRow{errRow(root, bundle, ref.Code, ref.Message)}, inventoryReport{}
	}
	if !ok {
		return nil, nil, nil, inventoryReport{}
	}
	flags := inboxFlags()
	resp, refusal, inv := l.cached(ctx, root, bundle, dir, "", &flags)
	row := jq.NewObj(
		keyRoot, root.ID, keyBundle, bundle, keyDir, bundleDir(bundle),
		keyRepo, bundleRepo(dir), keyPr, numericPr(bundle), keyModel, postModel(dir),
	)
	if refusal != nil {
		row.Set(keyHead, nil)
		row.Set(keyOpen, nil)
		row.Set(keyDeferred, nil)
		row.Set(keyAddressed, nil)
		row.Set(keyTerminal, nil)
		return row, nil, []ErrRow{errRow(root, bundle, refusal.Code, refusal.Message)}, inv
	}
	row.Set(keyHead, nullableString(resp.Data.Head.Fetched))
	row.Set(keyOpen, resp.Data.Verdict.Open)
	row.Set(keyDeferred, resp.Data.Verdict.Deferred)
	row.Set(keyAddressed, resp.Data.Verdict.Addressed)
	row.Set(keyTerminal, resp.Data.Verdict.Terminal)
	return row, resp, nil, inv
}

// Threads is one bundle's thread feed as threads.json holds it, nil when the
// bundle has none. It needs no findings store, so a fetched bundle answers.
func (l *Layer) Threads(ctx context.Context, rootID, bundle string) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, ok := l.rootByID(rootID)
	if !ok {
		return nil, ErrNotFound
	}
	dir, ok, ref := l.resolve(root, bundle)
	if ref != nil {
		return nil, ref
	}
	if !ok {
		return nil, ErrNotFound
	}
	data, row := l.threadView(root, bundle, dir)
	if row != nil {
		return nil, &core.RefusalError{Code: row.Code, Message: core.Msgf("%s", row.Message)}
	}
	return data, nil
}

// Detail composes one bundle's review view: the report, its gate, the thread
// feed, the artifact ledger, the sources, and any tolerated errors. A store
// refusal is the detail's own refusal envelope, never a half-empty report.
func (l *Layer) Detail(ctx context.Context, rootID, bundle string) (*View, error) {
	root, ok := l.rootByID(rootID)
	if !ok {
		return nil, ErrNotFound
	}
	dir, ok, ref := l.resolve(root, bundle)
	if ref != nil {
		return nil, ref
	}
	if !ok {
		return nil, ErrNotFound
	}
	flags := l.detailFlags()
	resp, refusal, inv := l.cached(ctx, root, bundle, dir, "", &flags)
	if refusal != nil {
		return nil, refusal
	}
	var errs []ErrRow
	threadsData, threadErr := l.threadView(root, bundle, dir)
	if threadErr != nil {
		errs = append(errs, *threadErr)
	}
	data := jq.NewObj(keyReport, normalizeReportData(root.Path, resp.Data))
	if resp.Gate == nil {
		data.Set(keyGate, nil)
	} else {
		data.Set(keyGate, resp.Gate.Wire())
	}
	data.Set(keyThreads, threadsData)
	data.Set(keyArtifacts, artifacts(bundle, inv.sources))
	data.Set(keyPartial, len(errs) > 0 || inv.cut)
	data.Set(keySources, sourcesWire(inv.sources))
	data.Set(keyErrors, errorsWire(errs))
	core.ScanCut(inv.cut, len(inv.sources)).Apply(data)
	view := &View{
		At:       resp.At,
		Next:     "run verdict show <repo> " + bundle + " --sig <sig> to read one finding",
		Repo:     bundleRepo(dir),
		Pr:       bundle,
		Warnings: l.detailWarnings(resp.Warnings, bundle, inv),
		Data:     data,
		Sources:  inv.sources,
		Errors:   errs,
	}
	return view, nil
}

// inventoryWarning names the source-inventory caps that truncated a view.
func (l *Layer) inventoryWarning(where string) string {
	return l.prefixed(fmt.Sprintf("source inventory capped at %d entries, %d MiB, or %d MiB per artifact under %s; sources[] is incomplete",
		maxInventoryEntries, maxInventoryMiB, sourceCap>>mibShift, where))
}

// detailWarnings adds the inventory warnings to a detail's composed warnings.
func (l *Layer) detailWarnings(base []string, bundle string, inv inventoryReport) []string {
	warnings := append([]string{}, base...)
	if inv.cut {
		warnings = append(warnings, l.inventoryWarning("bundle "+bundle))
	}
	return append(warnings, inv.notes...)
}

// Show returns one finding through the show service, byte-identical to
// `show --json`'s data object.
func (l *Layer) Show(ctx context.Context, rootID, bundle, sig string) (*View, error) {
	root, ok := l.rootByID(rootID)
	if !ok {
		return nil, ErrNotFound
	}
	dir, ok, ref := l.resolve(root, bundle)
	if ref != nil {
		return nil, ref
	}
	if !ok {
		return nil, ErrNotFound
	}
	read := core.ReadRequest{
		Runtime:  l.runtimeFor(),
		Repo:     bundleRepo(dir),
		Pr:       bundle,
		RepoRoot: root.Path,
	}
	resp, refusal := reportcore.RunShow(ctx, &core.ShowRequest{ReadRequest: read, Sig: sig})
	if refusal != nil {
		//nolint:wrapcheck // the typed refusal is the product error the transport renders.
		return nil, refusal
	}
	var record any
	if resp.Item != nil {
		record = resp.Item.Raw
	}
	data := jq.NewObj("item", record, "fix", nil)
	if resp.Fix != nil {
		data.Set("fix", resp.Fix.Wire())
	}
	next := "address via address-reviews mode, then post"
	if resp.Item == nil {
		next = "partial results — a miss is not proof of absence"
	}
	return &View{
		At:       resp.At,
		Next:     next,
		Repo:     resp.Repo,
		Pr:       resp.Pr,
		Warnings: append([]string{}, resp.Warnings...),
		Data:     resp.Receipt.Apply(data),
	}, nil
}
