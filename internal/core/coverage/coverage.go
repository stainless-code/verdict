// Package coverage evaluates an agent's diff-coverage attestation against the
// bundle's own hunk snapshot. Coverage never changes a finding, a status, or a
// post; it produces a summary and, when asked, a typed refusal.
package coverage

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/storepath"
)

// ChunkWarning is the one line a chunked bundle emits, surfaced only when the
// operator asked for the gate or the agent wrote an attestation.
const ChunkWarning = "coverage: chunked bundle — chunks[] is the attestation; coverage[] is ignored"

// Basis names what the coverage percentage is a percentage of.
const Basis = "full hunk spans, both sides and context"

// Field is the review.json key the attestation lives under. FieldChunks is the
// chunked bundle's equivalent: the manifest chunk names the review claimed.
const (
	Field       = "coverage"
	FieldChunks = "chunks"
	FieldFile   = "file"
	FieldRanges = "ranges"
	// RangesAll attests a whole file.
	RangesAll = "all"
)

const (
	hunksFile       = "/hunks.tsv"
	fullDiffFile    = "/full.diff"
	chunksDir       = "/chunks"
	manifestFile    = "/manifest.json"
	incrementalFile = "/incremental.diff"
	priorFile       = "/prior-coverage.json"
)

// Codes and messages.
const (
	// CodeIncomplete is the coverage gate's refusal.
	CodeIncomplete = "coverage-incomplete"
	// CodeBadReviewInput is the review-input refusal record's checker raises.
	CodeBadReviewInput = "bad-review-input"

	msgReviewProblem      = "review.json has %d problem(s); fix every one, then re-run"
	msgRangesWrongType    = "value must be a string"
	msgRangesWrongTypeFix = `use "1-240,300-320", "all", or omit it`

	msgHunksUnreadable = "hunks.tsv unreadable: %v"
	msgEntryNotObject  = "coverage: entry %d is not an object — ignored"
	msgEntryNoFile     = "coverage: entry %d has no file — ignored"
	msgBadRanges       = "coverage: %s has malformed ranges %q — counted as unattested"
	msgUnknownFile     = "coverage: %s is not a changed file with hunks — entry ignored"
	msgNotArray        = "coverage: is not an array — treated as an empty attestation"
	msgChunked         = ChunkWarning
	msgNoAttestation   = "coverage: no coverage[] attestation present"

	msgIncrementalNoPrior = "coverage: incremental bundle has no recorded prior coverage — grading against full hunks"
	msgPriorUnmappable    = "coverage: incremental diff for %q cannot be mapped " +
		"(binary, rename, or malformed hunk) — prior credit withheld for that file"
	msgPriorUnreadable  = "coverage: recorded prior coverage unreadable — no prior ranges credited"
	msgPriorBadRanges   = "coverage: prior entry %d has malformed ranges %q — ignored"
	msgPriorNotObject   = "coverage: prior entry %d is not an object — ignored"
	msgPriorNoFile      = "coverage: prior entry %d has no file — ignored"
	msgPriorNoRanges    = "coverage: prior entry %d has no ranges — ignored"
	msgPriorUnknownFile = "coverage: prior entry %d names %q with no hunks — ignored"
	msgPriorCarried     = "coverage: incremental — prior attestation carried %d line(s) over from the recorded prior round"
)

// Range is one 1-based inclusive source-line interval.
type Range struct{ Start, End int }

// Gap names the ranges of one file the agent did not attest.
type Gap struct {
	File   string `json:"file"`
	Ranges string `json:"ranges"`
}

// Summary is the one coverage shape: the stored receipt in post.json and
// record.json and the --json payload of next --coverage.
type Summary struct {
	Percent *int `json:"percent"`
	// Unattested is the per-file gap list; Gaps counts the same ranges.
	Unattested []Gap `json:"unattested,omitempty"`
	// AttestedRanges is the per-file attested union PersistPrior saves.
	AttestedRanges []Gap `json:"-"`
	Attested       int   `json:"attested"`
	Total          int   `json:"total"`
	Files          int   `json:"files"`
	Exempt         int   `json:"exempt"`
	Gaps           int   `json:"gaps"`
	Chunks         int   `json:"chunks,omitempty"`
	Chunked        bool  `json:"chunked,omitempty"`
	Present        bool  `json:"-"`
	// Incremental reports a delta bundle (incremental.diff present).
	Incremental bool `json:"-"`
	// ChunksAttested counts the manifest chunks the review claimed.
	ChunksAttested int `json:"-"`
	// PriorLines counts prior-attested lines the current claims did not
	// already cover.
	PriorLines int `json:"-"`
}

// ChunkReceipt returns the chunked bundle's stored attestation, or nil for a
// bundle with no chunk manifest.
func (s *Summary) ChunkReceipt() *core.ChunkCoverage {
	if s == nil || !s.Chunked {
		return nil
	}
	return &core.ChunkCoverage{Attested: s.ChunksAttested, Total: s.Chunks}
}

// Receipt returns the published receipt shape, or nil when the run has nothing
// to store.
func (s *Summary) Receipt() *core.CoverageSummary {
	if s == nil || s.Chunked || !s.Present {
		return nil
	}
	return &core.CoverageSummary{
		Percent:  s.Percent,
		Attested: s.Attested,
		Total:    s.Total,
		Files:    s.Files,
		Exempt:   s.Exempt,
		Gaps:     s.Gaps,
	}
}

const percentTotal = 100

// Measured reports whether the bundle had any non-exempt changed line.
func (s *Summary) Measured() bool { return s.Total > 0 }

// Complete reports a fully attested non-chunked run.
func (s *Summary) Complete() bool { return s.Percent != nil && *s.Percent == percentTotal }

type claim struct {
	file   string
	ranges []Range
	whole  bool
	bad    bool
}

// Evaluate reads the bundle's hunk snapshot and the review's attestation, and
// returns the summary plus the warnings a caller should surface. A chunked
// bundle is not evaluated line by line. generated is the shared
// generated-path predicate.
func Evaluate(dir string, review *jq.Obj, generated func(string) bool) (Summary, []string, *core.RefusalError) {
	if attested, total, ok := chunked(dir, review); ok {
		var warns []string
		_, _, problems := parseClaims(review, &warns)
		if len(problems) > 0 {
			return Summary{}, warns, badReviewInput(problems)
		}
		return Summary{Chunked: true, Chunks: total, ChunksAttested: attested}, nil, nil
	}
	rows, ref := loadRows(dir)
	if ref != nil {
		return Summary{}, nil, ref
	}
	files := intervalsByFile(rows)
	var warns []string
	claims, present, problems := parseClaims(review, &warns)
	if len(problems) > 0 {
		return Summary{}, warns, badReviewInput(problems)
	}
	warns = append(warns, unknownClaims(claims, files)...)
	sum, outWarns := summarizeIncremental(dir, files, claims, generated, &warns)
	sum.Present = present
	return sum, outWarns, nil
}

func badReviewInput(problems []core.Problem) *core.RefusalError {
	listed, omitted := core.ListProblems(problems)
	return &core.RefusalError{
		Code:              CodeBadReviewInput,
		Message:           core.Msgf(msgReviewProblem, len(problems)),
		Problems:          listed,
		ProblemsTruncated: omitted,
	}
}

func unknownClaims(claims []claim, files map[string][]Range) []string {
	var out []string
	for _, c := range claims {
		if _, ok := files[c.file]; !ok {
			out = append(out, fmt.Sprintf(msgUnknownFile, c.file))
		}
	}
	return out
}

func summarizeIncremental(dir string, files map[string][]Range, claims []claim,
	generated func(string) bool, warns *[]string,
) (Summary, []string) {
	current := attestation(files, claims)
	attested := current
	shifts, ok := loadIncrementalShifts(dir)
	if !ok {
		sum := summarize(files, attested, generated)
		sum.AttestedRanges = attestedGaps(files, attested, generated)
		return sum, *warns
	}
	prior, priorWarns, found := loadPrior(dir, files)
	*warns = append(*warns, priorWarns...)
	var effectivePrior map[string][]Range
	switch {
	case !found:
		*warns = append(*warns, msgIncrementalNoPrior)
	default:
		effectivePrior = translatePrior(prior, shifts, warns)
		attested = unionMaps(current, effectivePrior)
	}
	sum := summarize(files, attested, generated)
	sum.Incremental = true
	sum.AttestedRanges = attestedGaps(files, attested, generated)
	if found {
		sum.PriorLines = priorOnlyLines(files, effectivePrior, current, generated)
		if sum.PriorLines > 0 {
			*warns = append(*warns, fmt.Sprintf(msgPriorCarried, sum.PriorLines))
		}
	}
	return sum, *warns
}

func summarize(files map[string][]Range, attested map[string][]Range, generated func(string) bool) Summary {
	order := slices.Sorted(maps.Keys(files))

	var sum Summary
	for _, f := range order {
		all := files[f]
		if generated(f) {
			sum.Exempt++
			continue
		}
		sum.Files++
		sum.Total += span(all)
		read := intersect(all, attested[f])
		sum.Attested += span(read)
		if rest := subtract(all, read); len(rest) > 0 {
			sum.Unattested = append(sum.Unattested, Gap{File: f, Ranges: Format(rest)})
			sum.Gaps += len(rest)
		}
	}
	if sum.Total > 0 {
		percent := sum.Attested * percentTotal / sum.Total
		sum.Percent = &percent
	}
	return sum
}

func attestedGaps(files map[string][]Range, attested map[string][]Range, generated func(string) bool) []Gap {
	order := slices.Sorted(maps.Keys(files))
	var out []Gap
	for _, f := range order {
		if generated(f) {
			continue
		}
		if read := intersect(files[f], attested[f]); len(read) > 0 {
			out = append(out, Gap{File: f, Ranges: Format(read)})
		}
	}
	return out
}

func priorOnlyLines(files map[string][]Range, prior, current map[string][]Range,
	generated func(string) bool,
) int {
	n := 0
	for f, all := range files {
		if generated(f) {
			continue
		}
		extra := subtract(intersect(all, prior[f]), intersect(all, current[f]))
		n += span(extra)
	}
	return n
}

func unionMaps(a, b map[string][]Range) map[string][]Range {
	out := maps.Clone(a)
	for f, rs := range b {
		out[f] = merge(append(out[f], rs...))
	}
	return out
}

func translatePrior(prior map[string][]Range, shifts map[string]*fileShift,
	warns *[]string,
) map[string][]Range {
	out := make(map[string][]Range, len(prior))
	for _, file := range slices.Sorted(maps.Keys(prior)) {
		if moved, keep := movedPrior(prior[file], shifts[file], file, warns); keep {
			out[file] = moved
		}
	}
	return out
}

func movedPrior(ranges []Range, shift *fileShift, file string, warns *[]string) ([]Range, bool) {
	if shift == nil {
		return ranges, true
	}
	if shift.failed {
		if warns != nil {
			*warns = append(*warns, fmt.Sprintf(msgPriorUnmappable, file))
		}
		return nil, false
	}
	moved := shift.translate(ranges)
	return moved, len(moved) > 0
}

type priorClaim struct {
	File   string `json:"file"`
	Ranges string `json:"ranges"`
}

func loadPrior(dir string, files map[string][]Range) (map[string][]Range, []string, bool) {
	raw, err := noblock.ReadFile(dir + priorFile)
	if err != nil {
		return nil, nil, false
	}
	doc, derr := jq.Decode(raw)
	if derr != nil {
		return nil, []string{msgPriorUnreadable}, false
	}
	items, ok := doc.([]any)
	if !ok {
		return nil, []string{msgPriorUnreadable}, false
	}
	if len(items) == 0 {
		return nil, nil, false
	}
	out := map[string][]Range{}
	var warns []string
	for i, item := range items {
		f, rs, ok := priorEntry(item, i, files, &warns)
		if ok {
			out[f] = merge(append(out[f], rs...))
		}
	}
	return out, warns, true
}

func priorEntry(item any, i int, files map[string][]Range, warns *[]string) (string, []Range, bool) {
	m, ok := jq.AsMap(item)
	if !ok {
		*warns = append(*warns, fmt.Sprintf(msgPriorNotObject, i))
		return "", nil, false
	}
	file := strings.TrimSpace(jq.Str(m[FieldFile]))
	if file == "" {
		*warns = append(*warns, fmt.Sprintf(msgPriorNoFile, i))
		return "", nil, false
	}
	if _, ok := files[file]; !ok {
		*warns = append(*warns, fmt.Sprintf(msgPriorUnknownFile, i, file))
		return "", nil, false
	}
	parsed, ok := priorRanges(m, i, warns)
	if !ok {
		return "", nil, false
	}
	return file, parsed, true
}

func priorRanges(m map[string]any, i int, warns *[]string) ([]Range, bool) {
	val, present := m[FieldRanges]
	if !present {
		*warns = append(*warns, fmt.Sprintf(msgPriorNoRanges, i))
		return nil, false
	}
	s, isStr := val.(string)
	if !isStr {
		*warns = append(*warns, fmt.Sprintf(msgPriorBadRanges, i, fmt.Sprintf("%v", val)))
		return nil, false
	}
	ranges := strings.TrimSpace(s)
	if ranges == "" || ranges == RangesAll {
		*warns = append(*warns, fmt.Sprintf(msgPriorNoRanges, i))
		return nil, false
	}
	parsed, err := ParseRanges(ranges)
	if err != nil {
		*warns = append(*warns, fmt.Sprintf(msgPriorBadRanges, i, ranges))
		return nil, false
	}
	return parsed, true
}

// PersistPrior keeps prior-coverage.json current for the next round: a
// non-chunked round writes the attested union it just graded, and an empty
// union removes the file. A chunked incremental round translates the recorded
// prior through its delta, and a full one drops the file.
func PersistPrior(dir string, sum *Summary) error {
	if sum == nil {
		return nil
	}
	if sum.Chunked {
		return persistChunkedPrior(dir)
	}
	if len(sum.AttestedRanges) == 0 {
		return ClearPrior(dir)
	}
	return writePrior(dir, sum.AttestedRanges)
}

func persistChunkedPrior(dir string) error {
	shifts, incremental := loadIncrementalShifts(dir)
	prior, readable := readPrior(dir)
	if !incremental || !readable {
		return ClearPrior(dir)
	}
	gaps := priorGaps(translatePrior(prior, shifts, nil))
	if len(gaps) == 0 {
		return ClearPrior(dir)
	}
	return writePrior(dir, gaps)
}

func readPrior(dir string) (map[string][]Range, bool) {
	raw, err := noblock.ReadFile(dir + priorFile)
	if err != nil {
		return nil, false
	}
	doc, derr := jq.Decode(raw)
	if derr != nil {
		return nil, false
	}
	items, ok := doc.([]any)
	if !ok {
		return nil, false
	}
	out := make(map[string][]Range, len(items))
	for _, item := range items {
		file, ranges, ok := readPriorEntry(item)
		if !ok {
			return nil, false
		}
		out[file] = merge(append(out[file], ranges...))
	}
	return out, len(out) > 0
}

func readPriorEntry(item any) (string, []Range, bool) {
	m, isMap := jq.AsMap(item)
	if !isMap {
		return "", nil, false
	}
	file := strings.TrimSpace(jq.Str(m[FieldFile]))
	stored, isStr := m[FieldRanges].(string)
	if file == "" || !isStr {
		return "", nil, false
	}
	parsed, err := ParseRanges(strings.TrimSpace(stored))
	if err != nil || len(parsed) == 0 {
		return "", nil, false
	}
	return file, parsed, true
}

func priorGaps(ranges map[string][]Range) []Gap {
	var out []Gap
	for _, file := range slices.Sorted(maps.Keys(ranges)) {
		if len(ranges[file]) > 0 {
			out = append(out, Gap{File: file, Ranges: Format(ranges[file])})
		}
	}
	return out
}

func writePrior(dir string, gaps []Gap) error {
	entries := make([]priorClaim, 0, len(gaps))
	for _, g := range gaps {
		entries = append(entries, priorClaim(g))
	}
	raw, err := jq.MarshalIndent(entries, "", "  ")
	if err != nil {
		//nolint:wrapcheck // locally constructed message; record seals it
		return fmt.Errorf("could not encode prior coverage: %w", err)
	}
	return atomic.WriteFile(dir+priorFile, append(raw, '\n'))
}

// ClearPrior drops the recorded prior attribution; a prior that is already
// gone is not an error.
func ClearPrior(dir string) error {
	err := storepath.Remove(dir + priorFile)
	if err == nil || os.IsNotExist(err) {
		return nil
	}
	return fmt.Errorf("could not remove prior coverage: %w", err) //nolint:wrapcheck // the caller seals it
}

func attestation(files map[string][]Range, claims []claim) map[string][]Range {
	attested := map[string][]Range{}
	for _, c := range claims {
		if c.bad {
			continue
		}
		switch {
		case c.whole:
			attested[c.file] = merge(append(attested[c.file], files[c.file]...))
		case len(c.ranges) > 0:
			attested[c.file] = merge(append(attested[c.file], c.ranges...))
		}
	}
	return attested
}

func parseClaims(review *jq.Obj, warns *[]string) ([]claim, bool, []core.Problem) {
	if review == nil {
		return nil, false, nil
	}
	raw, ok := review.Get(Field)
	if !ok {
		return nil, false, nil
	}
	items, isArr := raw.([]any)
	if !isArr {
		*warns = append(*warns, msgNotArray)
		return nil, true, nil
	}
	out, problems := collectClaims(items, warns)
	return out, true, problems
}

func collectClaims(items []any, warns *[]string) ([]claim, []core.Problem) {
	out := make([]claim, 0, len(items))
	var problems []core.Problem
	for i, item := range items {
		c, ok, p := claimAt(item, i, warns)
		if p != nil {
			problems = append(problems, *p)
		}
		if ok {
			out = append(out, c)
		}
	}
	return out, problems
}

func claimAt(item any, i int, warns *[]string) (claim, bool, *core.Problem) {
	obj, isObj := item.(*jq.Obj)
	if !isObj || obj == nil {
		*warns = append(*warns, fmt.Sprintf(msgEntryNotObject, i))
		return claim{}, false, nil
	}
	file := strings.TrimSpace(jq.Str(fieldOf(obj, FieldFile)))
	if file == "" {
		*warns = append(*warns, fmt.Sprintf(msgEntryNoFile, i))
		return claim{}, false, nil
	}
	ranges, whole, bad, problem := claimRanges(obj, file, i, warns)
	return claim{file: file, ranges: ranges, whole: whole, bad: bad}, true, problem
}

func claimRanges(obj *jq.Obj, file string, i int, warns *[]string) ([]Range, bool, bool, *core.Problem) {
	ranges, present, wrongType := rangeField(obj)
	switch {
	case wrongType:
		return nil, false, true, rangesWrongType(i)
	case !present:
		*warns = append(*warns, fmt.Sprintf(msgBadRanges, file, jq.Str(mustField(obj, FieldRanges))))
		return nil, false, true, nil
	case ranges == "" || ranges == RangesAll:
		return nil, true, false, nil
	default:
		parsed, err := ParseRanges(ranges)
		if err != nil {
			*warns = append(*warns, fmt.Sprintf(msgBadRanges, file, ranges))
			return nil, false, true, nil
		}
		return parsed, false, false, nil
	}
}

func rangesWrongType(i int) *core.Problem {
	return &core.Problem{
		Path:    fmt.Sprintf("$.coverage[%d].ranges", i),
		Code:    core.ProblemCodeWrongType,
		Level:   core.ProblemLevelError,
		Message: msgRangesWrongType,
		Fix:     msgRangesWrongTypeFix,
	}
}

func fieldOf(o *jq.Obj, key string) any {
	v, _ := o.Get(key)
	return v
}

func mustField(o *jq.Obj, key string) any { return fieldOf(o, key) }

func rangeField(o *jq.Obj) (value string, present, wrongType bool) {
	raw, ok := o.Get(FieldRanges)
	if !ok {
		return "", true, false
	}
	s, isStr := raw.(string)
	if !isStr {
		if raw == nil {
			return "", false, false
		}
		return "", true, true
	}
	return strings.TrimSpace(s), true, false
}

func loadRows(dir string) ([]hunks.Hunk, *core.RefusalError) {
	rows, err := hunks.Load(dir)
	if err != nil {
		return nil, &core.RefusalError{Code: CodeIncomplete, Message: core.Msgf(msgHunksUnreadable, err)}
	}
	if rows != nil {
		return rows, nil
	}
	raw, rerr := noblock.ReadFile(dir + fullDiffFile)
	if rerr == nil {
		return hunks.Parse(string(raw)), nil
	}
	return nil, nil
}

func chunked(dir string, review *jq.Obj) (attested, total int, ok bool) {
	raw, err := noblock.ReadFile(dir + chunksDir + manifestFile)
	if err != nil {
		return 0, 0, false
	}
	doc, derr := jq.Decode(raw)
	if derr != nil {
		return 0, 0, true
	}
	man, isMap := jq.AsMap(doc)
	if !isMap {
		return 0, 0, true
	}
	names := manifestChunkNames(man)
	return claimedChunks(review, names), len(names), true
}

func manifestChunkNames(man map[string]any) []string {
	var names []string
	for _, item := range jq.Elements(man[FieldChunks]) {
		m, isMap := jq.AsMap(item)
		if !isMap {
			continue
		}
		if name := jq.Str(m["name"]); name != "" {
			names = append(names, name)
		}
	}
	return names
}

func claimedChunks(review *jq.Obj, names []string) int {
	claimed, n := claimSet(review), 0
	for _, name := range names {
		if claimed[name] {
			n++
		}
	}
	return n
}

func claimSet(review *jq.Obj) map[string]bool {
	set := map[string]bool{}
	if review == nil {
		return set
	}
	items, isArr := fieldOf(review, FieldChunks).([]any)
	if !isArr {
		return set
	}
	for _, item := range items {
		if s, isStr := item.(string); isStr {
			set[s] = true
		}
	}
	return set
}

func intervalsByFile(rows []hunks.Hunk) map[string][]Range {
	out := map[string][]Range{}
	for _, row := range rows {
		out[row.File] = append(out[row.File], Range{Start: row.Start, End: row.End})
	}
	for f, rs := range out {
		out[f] = merge(rs)
	}
	return out
}

// Present reports whether the review carries a coverage key at all.
func Present(review *jq.Obj) bool {
	if review == nil {
		return false
	}
	_, ok := review.Get(Field)
	return ok
}

// ParseRanges normalizes "1-240,300-320". A zero, a reversed range, a
// non-numeric token, or an empty token is an error.
func ParseRanges(s string) ([]Range, error) {
	var out []Range
	for tok := range strings.SplitSeq(s, ",") {
		r, err := parseRange(strings.TrimSpace(tok))
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return merge(out), nil
}

func parseRange(tok string) (Range, error) {
	if tok == "" {
		return Range{}, jq.NewErr("empty range")
	}
	lo, hi, ok := cutRange(tok)
	if !ok {
		return Range{}, jq.NewErrf("malformed range %q", tok)
	}
	start, errS := strconv.Atoi(lo)
	end, errE := strconv.Atoi(hi)
	if errS != nil || errE != nil {
		return Range{}, jq.NewErrf("malformed range %q", tok)
	}
	if start < 1 || end < start {
		return Range{}, jq.NewErrf("malformed range %q", tok)
	}
	return Range{Start: start, End: end}, nil
}

func cutRange(tok string) (string, string, bool) {
	parts := strings.Split(tok, "-")
	switch len(parts) {
	case 1:
		return parts[0], parts[0], true
	case 2:
		lo, hi := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		if lo == "" || hi == "" {
			return "", "", false
		}
		return lo, hi, true
	default:
		return "", "", false
	}
}

// Format renders minimal ranges as "16-20,46-50".
func Format(ranges []Range) string {
	var b strings.Builder
	for i, r := range ranges {
		if i > 0 {
			b.WriteByte(',')
		}
		if r.Start == r.End {
			b.WriteString(strconv.Itoa(r.Start))
			continue
		}
		b.WriteString(strconv.Itoa(r.Start))
		b.WriteByte('-')
		b.WriteString(strconv.Itoa(r.End))
	}
	return b.String()
}

func merge(rs []Range) []Range {
	if len(rs) == 0 {
		return nil
	}
	sorted := make([]Range, len(rs))
	copy(sorted, rs)
	slices.SortFunc(sorted, func(a, b Range) int { return a.Start - b.Start })
	out := []Range{sorted[0]}
	for _, r := range sorted[1:] {
		last := &out[len(out)-1]
		if r.Start <= last.End+1 {
			if r.End > last.End {
				last.End = r.End
			}
			continue
		}
		out = append(out, r)
	}
	return out
}

func span(rs []Range) int {
	n := 0
	for _, r := range rs {
		n += r.End - r.Start + 1
	}
	return n
}

func intersect(a, b []Range) []Range {
	var out []Range
	for _, x := range a {
		for _, y := range b {
			start := max(x.Start, y.Start)
			end := min(x.End, y.End)
			if start <= end {
				out = append(out, Range{Start: start, End: end})
			}
		}
	}
	return merge(out)
}

func subtract(a, b []Range) []Range {
	out := append([]Range(nil), a...)
	for _, cut := range b {
		var next []Range
		for _, r := range out {
			next = append(next, cutOne(r, cut)...)
		}
		out = next
	}
	return out
}

func cutOne(r, cut Range) []Range {
	if cut.End < r.Start || cut.Start > r.End {
		return []Range{r}
	}
	var out []Range
	if cut.Start > r.Start {
		out = append(out, Range{Start: r.Start, End: cut.Start - 1})
	}
	if cut.End < r.End {
		out = append(out, Range{Start: cut.End + 1, End: r.End})
	}
	return out
}
