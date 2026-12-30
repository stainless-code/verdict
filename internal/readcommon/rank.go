package readcommon

import (
	"slices"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

// Status and kind filter values.
const (
	StatusAll      = "all"
	StatusOpen     = "open"
	StatusDeferred = "deferred"
	KindAll        = "all"
	KindInline     = "inline"
)

func statusRank(status string) int {
	switch status {
	case StatusOpen:
		return 0
	case StatusDeferred:
		return 1
	default:
		return 2
	}
}

func boolRank(v any) int {
	if v == true {
		return 0
	}
	return 1
}

// FieldOf reads one entry field (nil when absent or non-object).
func FieldOf(entry any, key string) any {
	m, ok := entry.(*jq.Obj)
	if !ok || m == nil {
		return nil
	}
	v, _ := m.Get(key)
	return v
}

// StatusOf reads an entry's status for filters and counts.
func StatusOf(entry any) string {
	if s, ok := FieldOf(entry, "status").(string); ok {
		return s
	}
	return ""
}

// NotReported is the [ReviewSig] of a finding that the last review did not
// report, where another finding it did report has the same name.
const NotReported = "none"

// ReviewSig is the name that the last recorded review, its plan, and its cross
// checks know a stored finding by. It is not the stored sig when the same words
// had another place in an earlier review.
func ReviewSig(entry any) string {
	if name := jq.StrOf(FieldOf(entry, "reported_as")); name != "" {
		return name
	}
	return jq.StrOf(FieldOf(entry, "sig"))
}

// KindOf reads an entry's kind for filters.
func KindOf(entry any) string {
	if s, ok := FieldOf(entry, "kind").(string); ok {
		return s
	}
	return ""
}

// Ranked is one ranked finding: the entry plus its 1-based rank.
type Ranked struct {
	Entry any
	Rank  int
}

// Rank owns the ranked filter: status/kind display filters, then the
// open-first severity-rigor-anchor-path-line-sig sort (stable, like jq's
// sort_by), then 1-based ranks. Null entries flow through the same way
// (their filters read null and their keys sort first).
func Rank(entries []any, statusF, kindF string) []Ranked {
	decorated := decorateEntries(entries, statusF, kindF)
	slices.SortStableFunc(decorated, compareDecorated)
	out := make([]Ranked, 0, len(decorated))
	for i := range decorated {
		out = append(out, Ranked{Entry: decorated[i].entry, Rank: i + 1})
	}
	return out
}

// TopOpenInline selects the highest-ranked open inline finding with the
// same eight-key order the report and next rankings use. It returns the
// entry's full sig ("" when the sig is missing or non-string, which callers
// keep refusing on) and the entry, or ("", nil) when no open inline finding
// exists. This is the one default-pick rule the fix verb shares with next.
func TopOpenInline(entries []any) (string, any) {
	decorated := decorateEntries(entries, StatusOpen, KindInline)
	slices.SortStableFunc(decorated, compareDecorated)
	if len(decorated) == 0 {
		return "", nil
	}
	entry := decorated[0].entry
	sig, _ := entrySig(entry)
	return sig, entry
}

// Selector narrows the store to the findings one fix run covers.
type Selector struct {
	Status string
	Kind   string
	Floor  string
	Paths  []string
	Sigs   []string
	Lenses []string
}

// Select returns the selector's findings in Rank order.
func Select(entries []any, sel *Selector) []Ranked {
	status, kind := sel.Status, sel.Kind
	if status == "" {
		status = StatusAll
	}
	if kind == "" {
		kind = KindAll
	}
	floor := config.SeverityRank(sel.Floor)
	wanted := make(map[string]bool, len(sel.Sigs))
	for _, sig := range sel.Sigs {
		wanted[sig] = true
	}
	wantedLenses := make(map[string]bool, len(sel.Lenses))
	for _, lens := range sel.Lenses {
		wantedLenses[lens] = true
	}
	var out []Ranked
	for _, ranked := range Rank(entries, status, kind) {
		if !selects(ranked.Entry, sel.Paths, wanted, floor, wantedLenses) {
			continue
		}
		out = append(out, ranked)
	}
	return out
}

func selects(entry any, paths []string, wanted map[string]bool, floor int, wantedLenses map[string]bool) bool {
	if len(wanted) > 0 {
		sig, _ := entrySig(entry)
		if !wanted[sig] {
			return false
		}
	}
	if !lensSelected(entry, wantedLenses) {
		return false
	}
	if !aboveFloor(FieldOf(entry, "severity"), floor) {
		return false
	}
	if len(paths) == 0 {
		return true
	}
	path, ok := FieldOf(entry, "path").(string)
	return ok && slices.ContainsFunc(paths, func(glob string) bool { return config.Match(glob, path) })
}

func lensSelected(entry any, wantedLenses map[string]bool) bool {
	if len(wantedLenses) == 0 {
		return true
	}
	lens, ok := FieldOf(entry, "lens").(string)
	return ok && lens != "" && wantedLenses[lens]
}

func aboveFloor(severity any, floor int) bool {
	if floor == 0 {
		return true
	}
	rank := config.SeverityRank(jq.StrOf(severity))
	return rank == 0 || rank >= floor
}

type rankKeys struct {
	path     any
	line     any
	sig      any
	status   int
	severity int
	rigor    int
	anchored int
	inBounds int
}

type decoratedEntry struct {
	entry any
	keys  rankKeys
}

func decorateEntries(entries []any, statusF, kindF string) []decoratedEntry {
	out := make([]decoratedEntry, 0, len(entries))
	for _, e := range entries {
		if statusF != StatusAll && StatusOf(e) != statusF {
			continue
		}
		if kindF != KindAll && KindOf(e) != kindF {
			continue
		}
		out = append(out, decoratedEntry{entry: e, keys: sortKeys(e)})
	}
	return out
}

//nolint:gocritic // value params keep the sort allocation-free; a pointer key table would allocate per entry.
func compareDecorated(a, b decoratedEntry) int {
	return compareRankKeys(a.keys, b.keys)
}

//nolint:gocritic // value params keep the sort allocation-free; a pointer key table would allocate per entry.
func compareRankKeys(a, b rankKeys) int {
	if c := cmpInt(a.status, b.status); c != 0 {
		return c
	}
	if c := cmpInt(a.severity, b.severity); c != 0 {
		return c
	}
	if c := cmpInt(a.rigor, b.rigor); c != 0 {
		return c
	}
	if c := cmpInt(a.anchored, b.anchored); c != 0 {
		return c
	}
	if c := cmpInt(a.inBounds, b.inBounds); c != 0 {
		return c
	}
	if c := Cmp(a.path, b.path); c != 0 {
		return c
	}
	if c := Cmp(a.line, b.line); c != 0 {
		return c
	}
	return Cmp(a.sig, b.sig)
}

func sortKeys(e any) rankKeys {
	path := FieldOf(e, "path")
	if path == nil || path == false {
		path = ""
	}
	line := FieldOf(e, "line")
	if line == nil || line == false {
		line = 0
	}
	return rankKeys{
		status:   statusRank(StatusOf(e)),
		severity: core.TierRank(FieldOf(e, "severity")),
		rigor:    core.RungRank(FieldOf(e, "rigor")),
		anchored: boolRank(FieldOf(e, "anchored")),
		inBounds: boolRank(FieldOf(e, "inBounds")),
		path:     path,
		line:     line,
		sig:      FieldOf(e, "sig"),
	}
}

// Locator owns the ranked locator: path[:line] when path is truthy
// (null/false read falsy; 0 and "" read truthy, like jq), else the heading
// fallback. Rendering follows \(...) interpolation (null reads "").
func Locator(entry any) string {
	path := FieldOf(entry, "path")
	if !Truthy(path) {
		return jq.Interp(entryHeading(entry))
	}
	locator := jq.Interp(path)
	if line := FieldOf(entry, "line"); Truthy(line) {
		locator += ":" + jq.Interp(line)
	}
	return locator
}

func entryHeading(entry any) any {
	heading := FieldOf(entry, "heading")
	if heading == nil || heading == false {
		return "?"
	}
	return heading
}

// Prefix takes the first 8 runes, mirroring jq's [0:8] codepoint slice
// (sigs are hex, so bytes and runes agree).
func Prefix(s string) string {
	return PrefixN(s, sigPrefixLen)
}

// PrefixN takes the first n runes.
func PrefixN(s string, n int) string {
	return prefixRunes(s, n)
}

const sigPrefixLen = 8

func prefixRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) > n {
		return string(runes[:n])
	}
	return s
}

// CountStatus counts ranked entries with the given status.
func CountStatus(ranked []Ranked, status string) int {
	n := 0
	for _, r := range ranked {
		if StatusOf(r.Entry) == status {
			n++
		}
	}
	return n
}

// CountOpen counts whole-store open findings (the gate's whole-store key:
// display filters never narrow a gate).
func CountOpen(entries []any) int {
	n := 0
	for _, e := range entries {
		if StatusOf(e) == StatusOpen {
			n++
		}
	}
	return n
}
