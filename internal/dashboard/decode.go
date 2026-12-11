package dashboard

import (
	"context"

	"github.com/stainless-code/verdict/internal/core/query"
	"github.com/stainless-code/verdict/internal/jq"
)

type source interface {
	Roots(ctx context.Context) *query.View
	Bundles(ctx context.Context, pattern string) (*query.View, error)
	Detail(ctx context.Context, rootID, bundle string) (*query.View, error)
	Diff(ctx context.Context, rootID, bundle string) (*query.View, error)
	Compare(ctx context.Context, rootID, bundle, baseline string) (*query.View, error)
	Copy(ctx context.Context, rootID, bundle, sig string) (*query.View, error)
	Cost(ctx context.Context, by string) (*query.View, error)
	Precision(ctx context.Context, by string) (*query.View, error)
	Changes(ctx context.Context) <-chan query.Change
	Invalidate()
}

type snapshot struct {
	counts    *counts
	at        string
	roots     []rootRow
	rows      []bundleRow
	refused   []refusedRow
	warnings  []string
	partial   bool
	truncated bool
}

type counts struct {
	bundles, open, deferred, addressed, terminal int
}

type rootRow struct {
	id, path string
	bundles  int
}

type bundleRow struct {
	root, bundle, repo, model, head     string
	open, deferred, addressed, terminal int
	refused                             bool
}

type refusedRow struct {
	root, bundle, code, message string
}

func load(ctx context.Context, src source) (*snapshot, error) {
	bundles, err := src.Bundles(ctx, "")
	if err != nil {
		return nil, err //nolint:wrapcheck // Run renders the layer's typed refusal as is
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return decode(src.Roots(ctx), bundles), nil
}

func decode(roots, bundles *query.View) *snapshot {
	s := &snapshot{at: bundles.At, warnings: bundles.Warnings}
	data := bundles.Data
	s.partial = truthy(field(data, "partial"))
	s.truncated = truthy(field(data, "truncated"))
	if c := asObj(field(data, "counts")); c != nil {
		s.counts = &counts{
			bundles: intField(c, "bundles"), open: intField(c, "open"), deferred: intField(c, "deferred"),
			addressed: intField(c, "addressed"), terminal: intField(c, "terminal"),
		}
	}
	for _, v := range jq.Elements(field(data, "rows")) {
		s.rows = append(s.rows, decodeRow(v))
	}
	for _, v := range jq.Elements(field(data, "errors")) {
		o := asObj(v)
		s.refused = append(s.refused, refusedRow{
			root: strField(o, "root"), bundle: strField(o, "bundle"),
			code: strField(o, "code"), message: strField(o, "message"),
		})
	}
	for _, v := range jq.Elements(field(roots.Data, "roots")) {
		o := asObj(v)
		s.roots = append(s.roots, rootRow{id: strField(o, "id"), path: strField(o, "path"), bundles: intField(o, "bundles")})
	}
	return s
}

func decodeRow(v any) bundleRow {
	o := asObj(v)
	row := bundleRow{
		root: strField(o, "root"), bundle: strField(o, "bundle"), repo: strField(o, "repo"),
		model: strField(o, "model"), head: strField(o, "head"),
	}
	open, ok := intOf(field(o, "open"))
	if !ok {
		row.refused = true
		return row
	}
	row.open = open
	row.deferred = intField(o, "deferred")
	row.addressed = intField(o, "addressed")
	row.terminal = intField(o, "terminal")
	return row
}

func intOf(v any) (int, bool) {
	switch n := v.(type) {
	case int64:
		return int(n), true
	case uint64:
		return int(n), true //nolint:gosec // a count; never near the int range
	default:
		return jq.IntOf(v)
	}
}

func field(o *jq.Obj, key string) any {
	if o == nil {
		return nil
	}
	v, _ := o.Get(key)
	return v
}

func strField(o *jq.Obj, key string) string {
	if s, ok := field(o, key).(string); ok {
		return s
	}
	return ""
}

func asObj(v any) *jq.Obj {
	if o, ok := v.(*jq.Obj); ok {
		return o
	}
	return nil
}

func intField(o *jq.Obj, key string) int {
	n, _ := intOf(field(o, key))
	return n
}

func truthy(v any) bool {
	b, ok := v.(bool)
	return ok && b
}
