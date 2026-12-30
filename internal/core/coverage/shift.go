package coverage

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/noblock"
)

const (
	hunkOpenPrefix  = "@@"
	contextLine     = ' '
	addedLine       = '+'
	removedLine     = '-'
	noNewlineEscape = '\\'
	binaryFileMark  = "Binary files "
	binaryPatchMark = "GIT binary patch"
	renameFromMark  = "rename from "
	renameToMark    = "rename to "
	deletedFileMark = "+++ /dev/null"
)

type shiftSegment struct{ start, end, delta int }

type fileShift struct {
	segments []shiftSegment
	failed   bool
}

type hunkHead struct{ oldStart, oldCount, newStart, newCount int }

func (fs *fileShift) translate(ranges []Range) []Range {
	if fs == nil || fs.failed {
		return nil
	}
	var out []Range
	for _, r := range ranges {
		out = append(out, fs.translateOne(r)...)
	}
	return merge(out)
}

func (fs *fileShift) translateOne(r Range) []Range {
	var out []Range
	for _, seg := range fs.segments {
		if lo, hi := max(r.Start, seg.start), min(r.End, seg.end); lo <= hi {
			out = append(out, Range{Start: lo + seg.delta, End: hi + seg.delta})
		}
	}
	return out
}

func loadIncrementalShifts(dir string) (map[string]*fileShift, bool) {
	raw, err := noblock.ReadFile(dir + incrementalFile)
	if err != nil {
		return nil, false
	}
	return parseShifts(string(raw))
}

func parseShifts(raw string) (map[string]*fileShift, bool) {
	_, sections := hunks.Sections(raw)
	if len(sections) == 0 {
		return nil, false
	}
	shifts := make(map[string]*fileShift, len(sections))
	for _, section := range sections {
		file, shift := parseSection(section)
		if file != "" {
			shifts[file] = shift
		}
	}
	return shifts, true
}

func parseSection(section string) (string, *fileShift) {
	lines := strings.Split(strings.TrimSuffix(section, "\n"), "\n")
	file := hunks.SectionNames(section).New
	if file == "" {
		return "", nil
	}
	shift := &fileShift{}
	if unmappable(lines) || !shift.read(lines[1:]) {
		shift.failed = true
		shift.segments = nil
	}
	return file, shift
}

func unmappable(lines []string) bool {
	return slices.ContainsFunc(lines, unmappableLine)
}

func unmappableLine(ln string) bool {
	return strings.HasPrefix(ln, binaryFileMark) || strings.HasPrefix(ln, binaryPatchMark) ||
		strings.HasPrefix(ln, renameFromMark) || strings.HasPrefix(ln, renameToMark) ||
		strings.HasPrefix(ln, deletedFileMark)
}

type hunkParse struct {
	body []string
	head hunkHead
}

func (fs *fileShift) read(lines []string) bool {
	parsed, ok := hunkHeads(lines)
	if !ok {
		return false
	}
	oldNext, newNext := 1, 1
	for _, h := range parsed {
		if !fs.apply(h, oldNext, newNext) {
			return false
		}
		oldNext, newNext = h.head.resume()
	}
	fs.keep(oldNext, math.MaxInt, newNext-oldNext)
	return true
}

func (fs *fileShift) apply(h hunkParse, oldNext, newNext int) bool {
	if h.head.gapEnd() < oldNext-1 {
		return false
	}
	fs.keep(oldNext, h.head.gapEnd(), newNext-oldNext)
	return fs.keepContext(h.head, h.body)
}

func hunkHeads(lines []string) ([]hunkParse, bool) {
	var out []hunkParse
	for i := 0; i < len(lines); {
		if !strings.HasPrefix(lines[i], hunkOpenPrefix) {
			i++
			continue
		}
		head, ok := parseHunkHeader(lines[i])
		if !ok {
			return nil, false
		}
		body, end := hunkBody(lines, i+1)
		out = append(out, hunkParse{head: head, body: body})
		i = end
	}
	return out, true
}

func (fs *fileShift) keep(start, end, delta int) {
	if end >= start {
		fs.segments = append(fs.segments, shiftSegment{start: start, end: end, delta: delta})
	}
}

func (fs *fileShift) keepContext(head hunkHead, body []string) bool {
	run := &hunkRun{old: head.oldStart, new: head.newStart}
	for _, ln := range body {
		if !run.feed(ln) {
			return false
		}
	}
	run.flush()
	fs.segments = append(fs.segments, run.segments...)
	return run.oldUsed == head.oldCount && run.newUsed == head.newCount
}

type hunkRun struct {
	cur              *shiftSegment
	segments         []shiftSegment
	old, new         int
	oldUsed, newUsed int
}

func (r *hunkRun) feed(ln string) bool {
	switch ln[0] {
	case noNewlineEscape:
		return true
	case contextLine:
		r.context()
	case removedLine:
		r.removed()
	case addedLine:
		r.added()
	default:
		return false
	}
	return true
}

func (r *hunkRun) context() {
	if r.cur == nil {
		r.cur = &shiftSegment{start: r.old, end: r.old, delta: r.new - r.old}
	}
	r.cur.end = r.old
	r.old, r.new = r.old+1, r.new+1
	r.oldUsed, r.newUsed = r.oldUsed+1, r.newUsed+1
}

func (r *hunkRun) removed() {
	r.flush()
	r.old, r.oldUsed = r.old+1, r.oldUsed+1
}

func (r *hunkRun) added() {
	r.flush()
	r.new, r.newUsed = r.new+1, r.newUsed+1
}

func (r *hunkRun) flush() {
	if r.cur != nil {
		r.segments = append(r.segments, *r.cur)
		r.cur = nil
	}
}

func (h hunkHead) gapEnd() int {
	if h.oldCount == 0 {
		return h.oldStart
	}
	return h.oldStart - 1
}

// resume is the first prior-head and current-head line after the hunk. Either
// span may be empty: a zero count names the line before the hunk's position,
// so its following line is start+1 — that is what makes a pure insertion leave
// old line K alone and shift everything past it.
func (h hunkHead) resume() (int, int) {
	return spanEnd(h.oldStart, h.oldCount), spanEnd(h.newStart, h.newCount)
}

func spanEnd(start, count int) int {
	if count == 0 {
		return start + 1
	}
	return start + count
}

func hunkBody(lines []string, start int) ([]string, int) {
	end := start
	for end < len(lines) && isBodyLine(lines[end]) {
		end++
	}
	return lines[start:end], end
}

func isBodyLine(ln string) bool {
	if ln == "" {
		return false
	}
	switch ln[0] {
	case contextLine, addedLine, removedLine, noNewlineEscape:
		return true
	default:
		return false
	}
}

func parseHunkHeader(ln string) (hunkHead, bool) {
	fields := strings.Fields(ln)
	if len(fields) < minHunkFields {
		return hunkHead{}, false
	}
	oldStart, oldCount, okOld := parseHunkSpan(fields[1], "-")
	newStart, newCount, okNew := parseHunkSpan(fields[2], "+")
	if !okOld || !okNew {
		return hunkHead{}, false
	}
	return hunkHead{oldStart: oldStart, oldCount: oldCount, newStart: newStart, newCount: newCount}, true
}

func parseHunkSpan(tok, side string) (int, int, bool) {
	if !strings.HasPrefix(tok, side) {
		return 0, 0, false
	}
	span := tok[len(side):]
	start, count := span, "1"
	if pre, post, ok := strings.Cut(span, ","); ok {
		start, count = pre, post
	}
	startN, errStart := strconv.Atoi(start)
	countN, errCount := strconv.Atoi(count)
	if errStart != nil || errCount != nil || startN < 0 || countN < 0 {
		return 0, 0, false
	}
	if startN > maxSpanLine || countN > maxSpanLine {
		return 0, 0, false
	}
	return startN, countN, true
}

const maxSpanLine = 1 << 29

const minHunkFields = 3
