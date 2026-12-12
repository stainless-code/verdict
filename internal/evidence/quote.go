package evidence

import (
	"cmp"
	"math"
	"strings"
	"unicode"
)

// A2 quote-matching bounds and tuning constants.
const (
	MaxQuoteLines    = 64
	MaxQuoteBytes    = 8192
	WindowSlop       = 3
	MinFragmentRunes = 12

	zeroWidthSpace = "\u200b"
	crlfSeq        = "\r\n"
	asciiSpace     = " "
)

// QuoteRequest names the diff path, side, line window, and quote text to
// verify against a DiffIndex.
type QuoteRequest struct {
	Path      string
	Side      string
	Quote     string
	Line      int
	StartLine int
}

// QuoteResult reports whether a quote verified against full.diff bytes.
type QuoteResult struct {
	Status     string
	Reason     string
	HunkKey    string
	MatchFrom  int
	MatchTo    int
	Translated bool
}

// Verified reports whether the quote matched the diff under A2 rules.
func (r QuoteResult) Verified() bool {
	return r.Status == StatusVerified
}

// QuoteLocation says where a quote's text sits on the side a request cites:
// Matches counts the line runs inside single hunks that carry it, and Nearest
// is the first line of the run closest to the cited line, zero without one.
type QuoteLocation struct {
	Matches int
	Nearest int
}

// NormalizeQuote applies the §2.3 rule 1 normalization: replace CRLF with LF,
// delete U+200B, collapse every run of Unicode whitespace per line to one ASCII
// space, trim both ends of each line, drop empty leading and trailing lines,
// and join the remaining lines with LF.
func NormalizeQuote(s string) (string, []string) {
	cleaned := strings.ReplaceAll(strings.ReplaceAll(s, crlfSeq, diffNewline), zeroWidthSpace, "")
	raw := strings.Split(cleaned, diffNewline)
	lines := make([]string, len(raw))
	for i, ln := range raw {
		lines[i] = normalizeLine(ln)
	}
	start := 0
	for start < len(lines) && lines[start] == "" {
		start++
	}
	end := len(lines)
	for end > start && lines[end-1] == "" {
		end--
	}
	trimmed := lines[start:end]
	if len(trimmed) == 0 {
		return "", nil
	}
	return strings.Join(trimmed, diffNewline), trimmed
}

// MatchQuote verifies req against idx using the A2 quote matcher.
func MatchQuote(idx *DiffIndex, req QuoteRequest) QuoteResult {
	normText, quoteLines := NormalizeQuote(req.Quote)
	if len(quoteLines) > MaxQuoteLines || len(normText) > MaxQuoteBytes {
		return unverified(ReasonQuoteTooLarge)
	}
	if !validRange(req.StartLine, req.Line) {
		return unverified(ReasonRangeInvalid)
	}
	df, side, reason := resolveQuoteTarget(idx, req)
	if reason != "" {
		return unverified(reason)
	}
	startLine, winStart, winEnd := quoteWindow(req.StartLine, req.Line)
	if res, matched := matchInSingleHunk(df, side, quoteLines, winStart, winEnd); matched {
		return res
	}
	if res, matched := idx.matchDiffPosition(req, side, quoteLines); matched {
		return res
	}
	return diagnoseQuoteMismatch(df, side, quoteLines, startLine, req.Line, winStart, winEnd)
}

func (d *DiffIndex) matchDiffPosition(req QuoteRequest, side string, quoteLines []string) (QuoteResult, bool) {
	n := len(quoteLines)
	if n == 0 || req.Line > len(d.positions) {
		return QuoteResult{}, false
	}
	end := &d.positions[req.Line-1]
	start := &d.positions[cmp.Or(req.StartLine, req.Line)-1]
	first := start.offset(req.Path, side)
	if first == 0 || end.hunk != start.hunk ||
		(req.StartLine > 0 && end.offset(req.Path, side)-first != n-1) {
		return QuoteResult{}, false
	}
	lines, hStart, _ := hunkSideLines(start.hunk, side)
	i := first - 1
	from := addClampedMax(hStart, i)
	if from < 1 || n > len(lines)-i || !matchLinesAt(lines[i:i+n], quoteLines) {
		return QuoteResult{}, false
	}
	return QuoteResult{
		Status:     StatusVerified,
		HunkKey:    start.hunk.Key(),
		MatchFrom:  from,
		MatchTo:    addClampedMax(from, n-1),
		Translated: true,
	}, true
}

func (p *diffPosition) offset(path, side string) int {
	if p.file == nil {
		return 0
	}
	if side == SideLeft && path == p.file.OldPath {
		return p.oldOffset
	}
	if side == SideRight && path == p.file.Canonical {
		return p.newOffset
	}
	return 0
}

// LocateQuote tells a wrong line number apart from wrong text after a
// text-differs or line-not-in-bundle result. It applies the matcher's own rule
// to every hunk of the cited file on the cited side, so citing the line it
// names would verify, and it reads hunk lines only, which bounds the cost by
// the diff. It verifies nothing. It reports false when the request names no
// path, side or line it can search, so that no match is never mistaken for it.
func LocateQuote(idx *DiffIndex, req QuoteRequest) (QuoteLocation, bool) {
	var loc QuoteLocation
	df, side, reason := resolveQuoteTarget(idx, req)
	if reason != "" {
		return loc, false
	}
	_, quoteLines := NormalizeQuote(req.Quote)
	if len(quoteLines) == 0 {
		return loc, true
	}
	for i := range df.Hunks {
		lines, hStart, _ := hunkSideLines(&df.Hunks[i], side)
		loc.scanHunk(lines, hStart, quoteLines, req.Line)
	}
	return loc, true
}

func (loc *QuoteLocation) scanHunk(lines []string, hStart int, quoteLines []string, cited int) {
	n := len(quoteLines)
	for i := 0; i+n <= len(lines); i++ {
		from := addClampedMax(hStart, i)
		if from >= 1 && matchLinesAt(lines[i:i+n], quoteLines) {
			loc.add(from, cited)
		}
	}
}

func (loc *QuoteLocation) add(from, cited int) {
	if loc.Matches == 0 || lineDistance(from, cited) < lineDistance(loc.Nearest, cited) {
		loc.Nearest = from
	}
	loc.Matches++
}

func resolveQuoteTarget(idx *DiffIndex, req QuoteRequest) (*DiffFile, string, string) {
	df, pathReason := idx.File(req.Path)
	if pathReason != "" {
		return nil, "", pathReason
	}
	side, ok := canonicalSide(req.Side)
	if !ok {
		return nil, "", ReasonLineNotInBundle
	}
	if side == SideRight && df.AbsentAtHead() {
		return nil, "", ReasonFileAbsentAtHead
	}
	if req.Line < 1 {
		return nil, "", ReasonLineNotInBundle
	}
	return df, side, ""
}

func validRange(startLine, line int) bool {
	if startLine < 0 {
		return false
	}
	return startLine == 0 || startLine <= line
}

func quoteWindow(reqStart, reqLine int) (startLine, winStart, winEnd int) {
	startLine = reqStart
	if startLine <= 0 {
		startLine = reqLine
	}
	return startLine, subClampedMin(startLine, WindowSlop, 1), addClampedMax(reqLine, WindowSlop)
}

func unverified(reason string) QuoteResult {
	return QuoteResult{Status: StatusUnverified, Reason: reason}
}

func canonicalSide(side string) (string, bool) {
	if side == "" || side == SideRight {
		return SideRight, true
	}
	if side == SideLeft {
		return SideLeft, true
	}
	return "", false
}

func matchInSingleHunk(df *DiffFile, side string, quoteLines []string, winStart, winEnd int) (QuoteResult, bool) {
	if len(quoteLines) == 0 {
		return QuoteResult{}, false
	}
	for i := range df.Hunks {
		h := &df.Hunks[i]
		lines, hStart, hEnd := hunkSideLines(h, side)
		if len(lines) == 0 || !rangesOverlap(hStart, hEnd, winStart, winEnd) {
			continue
		}
		if mFrom, mTo, ok := matchLinesInHunk(lines, hStart, quoteLines, winStart, winEnd); ok {
			return QuoteResult{
				Status:    StatusVerified,
				HunkKey:   h.Key(),
				MatchFrom: mFrom,
				MatchTo:   mTo,
			}, true
		}
	}
	return QuoteResult{}, false
}

func diagnoseQuoteMismatch(
	df *DiffFile,
	side string,
	quoteLines []string,
	startLine, line, winStart, winEnd int,
) QuoteResult {
	if !lineInsideHunk(df, side, line) {
		return unverified(ReasonLineNotInBundle)
	}
	if crossesHunks(df, side, quoteLines, startLine, line, winStart, winEnd) {
		return unverified(ReasonRangeCrossesHunks)
	}
	if side == SideRight && matchesDeletedLine(df, quoteLines, winStart, winEnd) {
		return unverified(ReasonDeletedLine)
	}
	if !anyHunkOverlaps(df, side, winStart, winEnd) {
		return unverified(ReasonLineNotInBundle)
	}
	return unverified(ReasonTextDiffers)
}

func lineInsideHunk(df *DiffFile, side string, line int) bool {
	for i := range df.Hunks {
		lines, hStart, hEnd := hunkSideLines(&df.Hunks[i], side)
		if len(lines) > 0 && line >= hStart && line <= hEnd {
			return true
		}
	}
	return false
}

func crossesHunks(df *DiffFile, side string, quoteLines []string, startLine, line, winStart, winEnd int) bool {
	if startLine < line && countOverlappingHunks(df, side, startLine, line) >= 2 {
		return true
	}
	if len(quoteLines) < 2 {
		return false
	}
	return matchAcrossHunks(df, side, quoteLines, winStart, winEnd)
}

func countOverlappingHunks(df *DiffFile, side string, from, to int) int {
	n := 0
	for i := range df.Hunks {
		lines, hStart, hEnd := hunkSideLines(&df.Hunks[i], side)
		if len(lines) > 0 && rangesOverlap(hStart, hEnd, from, to) {
			n++
		}
	}
	return n
}

type stitchedLine struct {
	text    string
	lineNo  int
	hunkIdx int
}

func matchAcrossHunks(df *DiffFile, side string, quoteLines []string, winStart, winEnd int) bool {
	stream := stitchHunkLines(df, side)
	n := len(quoteLines)
	if len(stream) < n {
		return false
	}
	for i := 0; i <= len(stream)-n; i++ {
		if crossesWindow(stream[i:i+n], quoteLines, winStart, winEnd) {
			return true
		}
	}
	return false
}

func crossesWindow(window []stitchedLine, quoteLines []string, winStart, winEnd int) bool {
	last := len(window) - 1
	if window[0].hunkIdx == window[last].hunkIdx {
		return false
	}
	if !rangesOverlap(window[0].lineNo, window[last].lineNo, winStart, winEnd) {
		return false
	}
	return matchStitchedAt(window, quoteLines)
}

func stitchHunkLines(df *DiffFile, side string) []stitchedLine {
	var stream []stitchedLine
	for hi := range df.Hunks {
		lines, hStart, _ := hunkSideLines(&df.Hunks[hi], side)
		for j, text := range lines {
			stream = append(stream, stitchedLine{
				text:    normalizeLine(text),
				lineNo:  addClampedMax(hStart, j),
				hunkIdx: hi,
			})
		}
	}
	return stream
}

func matchStitchedAt(window []stitchedLine, quoteLines []string) bool {
	last := len(quoteLines) - 1
	if !matchMultiLineEdges(window[0].text, window[last].text, quoteLines) {
		return false
	}
	for j := 1; j < last; j++ {
		if window[j].text != quoteLines[j] {
			return false
		}
	}
	return true
}

func matchesDeletedLine(df *DiffFile, quoteLines []string, winStart, winEnd int) bool {
	if len(quoteLines) == 0 {
		return false
	}
	for i := range df.Hunks {
		if hunkMatchesDeleted(&df.Hunks[i], quoteLines, winStart, winEnd) {
			return true
		}
	}
	return false
}

func hunkMatchesDeleted(h *DiffHunk, quoteLines []string, winStart, winEnd int) bool {
	if len(h.OldLines) == 0 {
		return false
	}
	newOverlaps := len(h.NewLines) > 0 && rangesOverlap(h.NewStart, h.NewEnd, winStart, winEnd)
	oldOverlaps := rangesOverlap(h.OldStart, h.OldEnd, winStart, winEnd)
	if !newOverlaps && !oldOverlaps {
		return false
	}
	return matchDeletedInHunk(h, quoteLines, winStart, winEnd, newOverlaps)
}

func matchDeletedInHunk(h *DiffHunk, quoteLines []string, winStart, winEnd int, hunkNewOverlaps bool) bool {
	n := len(quoteLines)
	if len(h.OldLines) < n {
		return false
	}
	for i := 0; i <= len(h.OldLines)-n; i++ {
		if deletedMatchAt(h, i, quoteLines, winStart, winEnd, hunkNewOverlaps) {
			return true
		}
	}
	return false
}

func deletedMatchAt(h *DiffHunk, i int, quoteLines []string, winStart, winEnd int, hunkNewOverlaps bool) bool {
	n := len(quoteLines)
	mFrom := addClampedMax(h.OldStart, i)
	mTo := addClampedMax(h.OldStart, i+n-1)
	if !hunkNewOverlaps && !rangesOverlap(mFrom, mTo, winStart, winEnd) {
		return false
	}
	return hasDeletedInSlice(h.OldIsDeleted[i:i+n]) && matchLinesAt(h.OldLines[i:i+n], quoteLines)
}

func hasDeletedInSlice(flags []bool) bool {
	for _, del := range flags {
		if del {
			return true
		}
	}
	return false
}

func anyHunkOverlaps(df *DiffFile, side string, winStart, winEnd int) bool {
	return countOverlappingHunks(df, side, winStart, winEnd) > 0
}

func hunkSideLines(h *DiffHunk, side string) ([]string, int, int) {
	if side == SideLeft {
		if len(h.OldLines) == 0 {
			return nil, 0, 0
		}
		return h.OldLines, h.OldStart, addClampedMax(h.OldStart, len(h.OldLines)-1)
	}
	if len(h.NewLines) == 0 {
		return nil, 0, 0
	}
	return h.NewLines, h.NewStart, addClampedMax(h.NewStart, len(h.NewLines)-1)
}

func matchLinesInHunk(hunkLines []string, hunkStart int, quoteLines []string, winStart, winEnd int) (int, int, bool) {
	n := len(quoteLines)
	if n == 0 || len(hunkLines) < n {
		return 0, 0, false
	}
	for i := 0; i <= len(hunkLines)-n; i++ {
		mFrom := addClampedMax(hunkStart, i)
		mTo := addClampedMax(hunkStart, i+n-1)
		if !rangesOverlap(mFrom, mTo, winStart, winEnd) {
			continue
		}
		if matchLinesAt(hunkLines[i:i+n], quoteLines) {
			return mFrom, mTo, true
		}
	}
	return 0, 0, false
}

func matchLinesAt(rawLines, quoteLines []string) bool {
	if len(quoteLines) == 1 {
		return matchSingleLine(rawLines[0], quoteLines[0])
	}
	return matchMultiLine(rawLines, quoteLines)
}

func matchSingleLine(rawLine, q string) bool {
	actual := normalizeLine(rawLine)
	if nonSpaceRunes(q) >= MinFragmentRunes {
		return strings.Contains(actual, q)
	}
	return actual == q
}

func matchMultiLine(rawLines, quoteLines []string) bool {
	last := len(quoteLines) - 1
	if !matchMultiLineEdges(normalizeLine(rawLines[0]), normalizeLine(rawLines[last]), quoteLines) {
		return false
	}
	for j := 1; j < last; j++ {
		if normalizeLine(rawLines[j]) != quoteLines[j] {
			return false
		}
	}
	return true
}

func matchMultiLineEdges(firstActual, lastActual string, quoteLines []string) bool {
	firstQuote := quoteLines[0]
	lastQuote := quoteLines[len(quoteLines)-1]
	if !strings.HasSuffix(firstActual, firstQuote) || !strings.HasPrefix(lastActual, lastQuote) {
		return false
	}
	if firstActual == firstQuote && lastActual == lastQuote {
		return true
	}
	return totalNonSpaceRunes(quoteLines) >= MinFragmentRunes
}

func totalNonSpaceRunes(lines []string) int {
	total := 0
	for _, ln := range lines {
		total += nonSpaceRunes(ln)
	}
	return total
}

func normalizeLine(s string) string {
	s = strings.ReplaceAll(s, zeroWidthSpace, "")
	return strings.Join(strings.Fields(s), asciiSpace)
}

func nonSpaceRunes(s string) int {
	n := 0
	for _, r := range s {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

func rangesOverlap(aStart, aEnd, bStart, bEnd int) bool {
	return aStart <= bEnd && bStart <= aEnd
}

func lineDistance(a, b int) int {
	return max(a-b, b-a)
}

func addClampedMax(a, b int) int {
	if b > 0 && a > math.MaxInt-b {
		return math.MaxInt
	}
	return a + b
}

func subClampedMin(a, b, floor int) int {
	if a < floor+b {
		return floor
	}
	return a - b
}
