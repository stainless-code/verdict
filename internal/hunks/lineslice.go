package hunks

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Span is an inclusive range of the file's own line numbers; the zero value
// means the side carries no line.
type Span struct {
	Start int
	End   int
}

// LineSlice is one part of a file section cut to fit a byte cap: the section's
// file header followed by hunks, so it reads as a diff on its own.
type LineSlice struct {
	Text string
	Old  Span
	New  Span
}

// sliceError says why a section cannot be sliced; operators read it as the
// tail of "cannot be sliced".
type sliceError string

func (e sliceError) Error() string { return string(e) }

const (
	errNoTextHunks = sliceError("it has no text hunks")
	errWideLine    = sliceError("one of its lines is larger than the cap")
	errNoRoom      = sliceError("its file and hunk headers leave no room under the cap")
	errBadHunk     = sliceError("a hunk does not match its header")
)

// SliceSection cuts one `diff --git` section into parts of at most maxBytes.
// Cuts fall between hunks; a hunk is cut between lines only when it cannot fit
// a part by itself, and each piece then gets a header carrying its real line
// numbers. A section whose hunks disagree with their headers is refused rather
// than renumbered by guesswork.
func SliceSection(section string, maxBytes int64) ([]LineSlice, error) {
	header, parsed, err := parseSection(section)
	if err != nil {
		return nil, err
	}
	room := int(maxBytes) - len(header)
	var units []LineSlice
	for i := range parsed {
		if len(parsed[i].text) <= room {
			units = append(units, parsed[i].unit(0, len(parsed[i].lines), parsed[i].text))
			continue
		}
		pieces, perr := parsed[i].split(room)
		if perr != nil {
			return nil, perr
		}
		units = append(units, pieces...)
	}
	return packUnits(header, units, room), nil
}

// packUnits fills each part with as many consecutive units as fit.
func packUnits(header string, units []LineSlice, room int) []LineSlice {
	var out []LineSlice
	var text []string
	var old, added Span
	used := 0
	seal := func() {
		if len(text) > 0 {
			out = append(out, LineSlice{Text: header + strings.Join(text, ""), Old: old, New: added})
		}
		text, old, added, used = nil, Span{}, Span{}, 0
	}
	for _, u := range units {
		if used+len(u.Text) > room {
			seal()
		}
		text = append(text, u.Text)
		old, added = cover(old, u.Old), cover(added, u.New)
		used += len(u.Text)
	}
	seal()
	return out
}

func cover(a, b Span) Span {
	switch {
	case a == Span{}:
		return b
	case b == Span{}:
		return a
	}
	return Span{Start: min(a.Start, b.Start), End: max(a.End, b.End)}
}

// bodyLine is one hunk line with any `\` marker that belongs to it, and the
// old and new line numbers the file is at when the line starts.
type bodyLine struct {
	text   string
	oldAt  int
	newAt  int
	oldLen int
	newLen int
}

func (l *bodyLine) changes() bool { return l.oldLen != l.newLen }

type sectionHunk struct {
	text    string
	heading string
	lines   []bodyLine
}

// hunkHeaderPattern is the two-way `@@` header; combined headers never match.
var hunkHeaderPattern = regexp.MustCompile(`^@@ -(\d{1,9}(?:,\d{1,9})?) \+(\d{1,9}(?:,\d{1,9})?) @@`)

func parseSection(section string) (string, []sectionHunk, error) {
	lines := strings.SplitAfter(section, newline)
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	at := 0
	for at < len(lines) && !strings.HasPrefix(lines[at], hunkHeader) {
		at++
	}
	if at == len(lines) {
		return "", nil, errNoTextHunks
	}
	out, err := parseHunks(lines[at:])
	if err != nil {
		return "", nil, err
	}
	return strings.Join(lines[:at], ""), out, nil
}

// parseHunks reads every hunk from the first `@@` line on. A joined provider
// patch leaves one blank line after a file's last hunk.
func parseHunks(lines []string) ([]sectionHunk, error) {
	var out []sectionHunk
	for at := 0; at < len(lines); {
		if len(out) > 0 && at == len(lines)-1 && lines[at] == newline {
			out[len(out)-1].trail(lines[at])
			break
		}
		h, used, err := parseHunk(lines[at:])
		if err != nil {
			return nil, err
		}
		out = append(out, h)
		at += used
	}
	return out, nil
}

// trail keeps bytes that follow the counted body on its last line, so a slice
// carries them and record's byte comparison still holds.
func (h *sectionHunk) trail(s string) {
	h.text += s
	h.lines[len(h.lines)-1].text += s
}

// hunkCursor walks one hunk body: where the file stands on each side, and how
// many lines the header still promises there.
type hunkCursor struct {
	oldAt, newAt     int
	oldLeft, newLeft int
}

func (c *hunkCursor) done() bool { return c.oldLeft == 0 && c.newLeft == 0 }

// take reads one body line, refusing one the header did not count.
func (c *hunkCursor) take(ln string) (bodyLine, error) {
	next := bodyLine{text: ln, oldAt: c.oldAt, newAt: c.newAt}
	switch ln[0] {
	case ' ', '\n':
		next.oldLen, next.newLen = 1, 1
	case '-':
		next.oldLen = 1
	case '+':
		next.newLen = 1
	default:
		return next, errBadHunk
	}
	c.oldAt, c.newAt = c.oldAt+next.oldLen, c.newAt+next.newLen
	c.oldLeft, c.newLeft = c.oldLeft-next.oldLen, c.newLeft-next.newLen
	if c.oldLeft < 0 || c.newLeft < 0 {
		return next, errBadHunk
	}
	return next, nil
}

// parseHunk reads the header at lines[0] and exactly the body it counts.
func parseHunk(lines []string) (sectionHunk, int, error) {
	header := strings.TrimSuffix(lines[0], newline)
	m := hunkHeaderPattern.FindStringSubmatch(header)
	if m == nil {
		return sectionHunk{}, 0, errBadHunk
	}
	var c hunkCursor
	c.oldAt, c.oldLeft = side(m[1])
	c.newAt, c.newLeft = side(m[2])
	h := sectionHunk{heading: header[len(m[0]):]}
	used, err := h.body(&c, lines)
	if err != nil {
		return sectionHunk{}, 0, err
	}
	h.text = strings.Join(lines[:used], "")
	return h, used, nil
}

// body reads the counted lines after the header and reports how many lines the
// whole hunk spans.
func (h *sectionHunk) body(c *hunkCursor, lines []string) (int, error) {
	used := 1
	for ; used < len(lines) && (!c.done() || h.marks(lines[used])); used++ {
		if err := h.read(c, lines[used]); err != nil {
			return 0, err
		}
	}
	if !c.done() || len(h.lines) == 0 {
		return 0, errBadHunk
	}
	return used, nil
}

// marks reports a `\` marker line, which belongs to the body line before it.
func (h *sectionHunk) marks(ln string) bool {
	return len(h.lines) > 0 && strings.HasPrefix(ln, `\`)
}

func (h *sectionHunk) read(c *hunkCursor, ln string) error {
	if h.marks(ln) {
		h.lines[len(h.lines)-1].text += ln
		return nil
	}
	next, err := c.take(ln)
	if err != nil {
		return err
	}
	h.lines = append(h.lines, next)
	return nil
}

// side returns the first line number a header's range covers and its count. A
// range with no line names the line before it, so its first number is one more.
func side(spec string) (first, n int) {
	first, n = parseRange(spec)
	if n == 0 {
		first++
	}
	return first, n
}

// unit renders lines[from:to] under text, recording the lines it covers.
func (h *sectionHunk) unit(from, to int, text string) LineSlice {
	var oldN, newN int
	for _, l := range h.lines[from:to] {
		oldN, newN = oldN+l.oldLen, newN+l.newLen
	}
	return LineSlice{
		Text: text,
		Old:  span(h.lines[from].oldAt, oldN),
		New:  span(h.lines[from].newAt, newN),
	}
}

func span(first, n int) Span {
	if n == 0 {
		return Span{}
	}
	return Span{Start: first, End: first + n - 1}
}

// split cuts one over-sized hunk between lines into pieces of at most room.
func (h *sectionHunk) split(room int) ([]LineSlice, error) {
	body := room - len(h.widestHeader())
	if body <= 0 {
		return nil, errNoRoom
	}
	cuts := []int{0}
	used := 0
	for i := range h.lines {
		n := len(h.lines[i].text)
		if n > body {
			return nil, errWideLine
		}
		if used+n > body {
			cuts = append(cuts, i)
			used = 0
		}
		used += n
	}
	cuts = h.keepTailChange(cuts, body)
	cuts = append(cuts, len(h.lines))
	out := make([]LineSlice, 0, len(cuts)-1)
	for i := 1; i < len(cuts); i++ {
		out = append(out, h.piece(cuts[i-1], cuts[i]))
	}
	return out, nil
}

// keepTailChange moves the last cut back to the previous change when the tail
// would otherwise be context only, which gives a reviewer nothing to review.
func (h *sectionHunk) keepTailChange(cuts []int, body int) []int {
	last := len(cuts) - 1
	if last == 0 || h.changed(cuts[last], len(h.lines)) {
		return cuts
	}
	size := h.size(cuts[last])
	for i := cuts[last] - 1; i > cuts[last-1]; i-- {
		size += len(h.lines[i].text)
		if size > body {
			break
		}
		if h.lines[i].changes() {
			cuts[last] = i
			break
		}
	}
	return cuts
}

// size is the byte length of the body from the given line on.
func (h *sectionHunk) size(from int) int {
	total := 0
	for _, l := range h.lines[from:] {
		total += len(l.text)
	}
	return total
}

func (h *sectionHunk) changed(from, to int) bool {
	return slices.ContainsFunc(h.lines[from:to], func(l bodyLine) bool { return l.changes() })
}

// widestHeader bounds the length of every piece header of this hunk.
func (h *sectionHunk) widestHeader() string {
	var oldN, newN int
	for _, l := range h.lines {
		oldN, newN = oldN+l.oldLen, newN+l.newLen
	}
	return pieceHeader(h.lines[0].oldAt+oldN, oldN, h.lines[0].newAt+newN, newN, h.heading)
}

func (h *sectionHunk) piece(from, to int) LineSlice {
	var body strings.Builder
	var oldN, newN int
	for _, l := range h.lines[from:to] {
		body.WriteString(l.text)
		oldN, newN = oldN+l.oldLen, newN+l.newLen
	}
	head := pieceHeader(headerStart(h.lines[from].oldAt, oldN), oldN, headerStart(h.lines[from].newAt, newN), newN, h.heading)
	return h.unit(from, to, head+body.String())
}

func headerStart(first, n int) int {
	if n == 0 {
		return first - 1
	}
	return first
}

func pieceHeader(oldStart, oldN, newStart, newN int, heading string) string {
	return fmt.Sprintf("@@ -%d,%d +%d,%d @@%s\n", oldStart, oldN, newStart, newN, heading)
}

// JoinTouching merges ranges of one file and side that continue each other,
// for the named files only: a hunk cut across two slices anchors as the one
// range git printed, and no two hunks git printed ever touch.
func JoinTouching(rows []Hunk, files map[string]bool) []Hunk {
	type key struct{ file, side string }
	last := map[key]int{}
	out := make([]Hunk, 0, len(rows))
	for _, h := range rows {
		k := key{h.File, h.Side}
		if at, seen := last[k]; seen && files[h.File] && out[at].End+1 == h.Start {
			out[at].End = h.End
			continue
		}
		last[k] = len(out)
		out = append(out, h)
	}
	return out
}
