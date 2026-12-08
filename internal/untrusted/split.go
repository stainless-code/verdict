package untrusted

import (
	"strings"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/fence"
)

// This file cuts a rendered Markdown body that is too large to publish whole.
// Each piece is published as a comment of its own, so a cut must not change
// how any byte reads: code stays code, a comment stays a comment, and no
// escape or reference link is torn apart.

const (
	htmlOpen  = "<!--"
	htmlClose = "-->"
	blankLine = "\n\n"
	blank     = " "
	// maxSplitDelim is the longest backtick run a cut repeats or keeps whole; a
	// span with a longer one is rewritten as escaped text.
	maxSplitDelim = 8
	// maxSplitFence is the longest fence a cut repeats; content that needs a
	// longer one has its marker runs broken instead.
	maxSplitFence = 32
	// maxSplitInfo is the longest fence language a cut repeats.
	maxSplitInfo = 24
	// maxAtomScan bounds the look ahead for the end of a link target or a tag.
	maxAtomScan = 4096
	maxEntity   = 8
)

// Blocks cuts a rendered Markdown body at its blank lines, keeping together
// what a blank line does not end: a fenced code block, an HTML comment, and a
// <details> region. Joining the result with a blank line gives the body back.
func Blocks(body string) []string {
	var (
		units []string
		unit  []string
		state blockState
	)
	for para := range strings.SplitSeq(body, blankLine) {
		unit = append(unit, para)
		for line := range strings.SplitSeq(para, newline) {
			state.read(line)
		}
		if !state.open() {
			units = append(units, strings.Join(unit, blankLine))
			unit = unit[:0]
		}
	}
	if len(unit) > 0 {
		units = append(units, strings.Join(unit, blankLine))
	}
	return units
}

// blockState is what is still open after the lines read so far.
type blockState struct {
	fence   fenceBlock
	details int
	comment bool
}

func (s *blockState) open() bool {
	return s.fence.run != "" || s.comment || s.details > 0
}

func (s *blockState) read(line string) {
	trimmed := strings.TrimSpace(line)
	switch {
	case s.fence.run != "":
		if s.fence.closedBy(dedent(line, s.fence.indent)) {
			s.fence = fenceBlock{}
		}
	case s.comment:
		s.comment = !strings.Contains(line, htmlClose)
	case opensCommentBlock(line):
		s.comment = true
	case strings.HasPrefix(trimmed, "<details"):
		s.details++
	case strings.HasPrefix(trimmed, "</details"):
		s.details = max(s.details-1, 0)
	default:
		if block, ok := openingFence(line); ok {
			s.fence = block
		}
	}
}

// opensCommentBlock reports a line that starts an HTML comment it does not end.
func opensCommentBlock(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, htmlOpen) && !strings.Contains(trimmed, htmlClose)
}

// The preference between two places to cut.
const (
	// cutInside is inside a code span, a link, or one line of a fence.
	cutInside = iota
	// cutToken is between two tokens of a prose line.
	cutToken
	// cutLine is between two lines.
	cutLine
)

// cut is one place a block may be divided: the piece before it ends with
// closer, and the piece after it starts with opener.
type cut struct {
	closer string
	opener string
	pos    int
	level  int
}

// Split cuts one block of [Blocks] into pieces fits accepts, where fits only
// turns false as a piece grows. A fence, comment, or code span a cut lands in
// is closed in the piece before it and reopened in the one after. A fence
// nested in a list item moves to column zero, because the next piece has no
// list item to hold it. A piece is larger than fits allows only when its
// first token alone is.
func Split(block string, fits func(piece string) bool) []string {
	if fits(block) {
		return []string{block}
	}
	var d splitDoc
	d.read(strings.Split(block, newline))
	return d.pieces(fits)
}

// pieces divides the rewritten block, front to back.
func (d *splitDoc) pieces(fits func(piece string) bool) []string {
	text := d.out.String()
	var (
		out   []string
		taken cut
		next  int
	)
	for !fits(taken.opener + text[taken.pos:]) {
		next = d.past(next, taken.pos)
		if next == len(d.cuts) {
			break
		}
		next = d.choose(next, taken.pos, func(c cut) bool { return fits(taken.opener + text[taken.pos:c.pos] + c.closer) })
		c := d.cuts[next]
		out = append(out, taken.opener+text[taken.pos:c.pos]+c.closer)
		taken = c
	}
	if rest := text[taken.pos:]; rest != "" {
		out = append(out, taken.opener+rest)
	}
	return out
}

// past is the first cut from index from that lies beyond pos.
func (d *splitDoc) past(from, pos int) int {
	for from < len(d.cuts) && d.cuts[from].pos <= pos {
		from++
	}
	return from
}

// choose picks the cut to take: the furthest one that fits, or an earlier line
// or token boundary that still fills half as much. When none fits it takes the
// first, so every piece makes progress.
func (d *splitDoc) choose(from, start int, fits func(cut) bool) int {
	best := d.furthest(from, fits)
	half := start + (d.cuts[best].pos-start)/2
	for level := cutLine; level > cutInside; level-- {
		if i := d.boundaryBefore(from, best, half, func(c cut) bool { return c.level >= level && fits(c) }); i >= 0 {
			return i
		}
	}
	return best
}

// boundaryBefore is the last cut from best down to from, at or past half, that
// is accepted, else -1.
func (d *splitDoc) boundaryBefore(from, best, half int, accepted func(cut) bool) int {
	for i := best; i >= from && d.cuts[i].pos >= half; i-- {
		if accepted(d.cuts[i]) {
			return i
		}
	}
	return -1
}

// furthest is the last cut from index from that fits, else from.
func (d *splitDoc) furthest(from int, fits func(cut) bool) int {
	low, high, best := from, len(d.cuts)-1, from
	for low <= high {
		mid := low + (high-low)/2
		if fits(d.cuts[mid]) {
			best, low = mid, mid+1
		} else {
			high = mid - 1
		}
	}
	return best
}

// splitDoc is a block rewritten for cutting, with every place it may be cut.
type splitDoc struct {
	out  strings.Builder
	cuts []cut
}

func (d *splitDoc) mark(c cut) {
	c.pos = d.out.Len()
	d.cuts = append(d.cuts, c)
}

// read walks the block's lines: fences, comments, and runs of prose.
func (d *splitDoc) read(lines []string) {
	for i := 0; i < len(lines); {
		if i > 0 {
			d.out.WriteString(newline)
			d.mark(cut{level: cutLine})
		}
		i = d.readBlock(lines, i)
	}
}

// readBlock writes the block that starts at line i and returns the line after
// it.
func (d *splitDoc) readBlock(lines []string, i int) int {
	if block, ok := openingFence(lines[i]); ok {
		return d.fence(block, lines, i+1)
	}
	if opensCommentBlock(lines[i]) {
		return d.comment(lines, i)
	}
	end := i + 1
	for end < len(lines) && proseContinues(lines[end]) {
		end++
	}
	d.prose(strings.Join(lines[i:end], newline))
	return end
}

func proseContinues(line string) bool {
	if strings.TrimSpace(line) == "" || opensCommentBlock(line) {
		return false
	}
	_, isFence := openingFence(line)
	return !isFence
}

// fence writes one fenced block at column zero under a fence no part of its
// content can close, wherever a line is cut.
func (d *splitDoc) fence(block fenceBlock, lines []string, i int) int {
	var content []string
	for ; i < len(lines); i++ {
		line := dedent(lines[i], block.indent)
		if block.closedBy(line) {
			i++
			break
		}
		content = append(content, line)
	}
	marker := block.run[0]
	longest := 0
	for _, line := range content {
		longest = max(longest, maxCharRun(line, marker))
	}
	run := max(len(block.run), longest+1)
	if run > maxSplitFence {
		for j := range content {
			content[j] = fence.BreakRuns(content[j], marker)
		}
		run = fenceRunMin
	}
	ticks := strings.Repeat(string(marker), run)
	opener := ticks + shortInfo(block.info)
	d.wrapped(opener, content, ticks, &cut{opener: opener + newline, closer: ticks})
	return i
}

// shortInfo is the language word every piece of a fence repeats, or "" when it
// would take the room the content needs.
func shortInfo(info string) string {
	if word := safeInfo(info); len(word) <= maxSplitInfo {
		return word
	}
	return ""
}

// comment writes one HTML comment block. The opener and closer stand alone, so
// text sharing their lines can be cut like the rest.
func (d *splitDoc) comment(lines []string, i int) int {
	var content []string
	if rest := strings.TrimPrefix(strings.TrimSpace(lines[i]), htmlOpen); rest != "" {
		content = append(content, rest)
	}
	end := i + 1
	for end < len(lines) && !strings.Contains(lines[end], htmlClose) {
		content = append(content, lines[end])
		end++
	}
	closing := htmlClose
	if end < len(lines) {
		before, after, _ := strings.Cut(lines[end], htmlClose)
		if before != "" {
			content = append(content, before)
		}
		closing += after
		end++
	}
	d.wrapped(htmlOpen, content, closing, &cut{opener: htmlOpen + newline, closer: htmlClose})
	return end
}

// wrapped writes first, content, and last, where a cut inside content ends the
// piece with edge's closer and starts the next with its opener.
func (d *splitDoc) wrapped(first string, content []string, last string, edge *cut) {
	d.out.WriteString(first + newline)
	inside := cut{level: cutInside, closer: newline + edge.closer, opener: edge.opener}
	for j, line := range content {
		if j > 0 {
			d.mark(cut{level: cutLine, closer: edge.closer, opener: edge.opener})
		}
		d.runes(line, inside)
		d.out.WriteString(newline)
	}
	d.out.WriteString(last)
}

// runes writes text, marking c between each two of its runes.
func (d *splitDoc) runes(text string, c cut) {
	for at, r := range text {
		if at > 0 {
			d.mark(c)
		}
		d.out.WriteRune(r)
	}
}

// prose writes one run of prose lines, marking the boundaries of its tokens.
func (d *splitDoc) prose(text string) {
	// ink is the last byte so far that is not a blank.
	var ink byte
	for i := 0; i < len(text); {
		kind, end := token(text, i)
		d.boundary(text, i, ink)
		d.write(kind, text[i:end])
		d.holdMention(text, i)
		ink = lastInk(ink, text[i:end])
		if text[i] == '\n' {
			d.lineStart(end < len(text))
		}
		i = end
	}
}

// write writes one token of prose.
func (d *splitDoc) write(kind int, text string) {
	switch kind {
	case tokenSpan:
		d.span(text)
	case tokenLink:
		d.link(text)
	default:
		d.out.WriteString(text)
	}
}

// lineStart marks the cut before a further line.
func (d *splitDoc) lineStart(more bool) {
	if more {
		d.mark(cut{level: cutLine})
	}
}

// holdMention breaks the '@' at i when only the byte before it keeps it from
// naming someone, which a cut between the two would remove.
func (d *splitDoc) holdMention(text string, i int) {
	if text[i] == '@' && handleLen(text[i+1:]) > 0 && !opensMention(text, i) {
		d.out.WriteString(zeroWidthSpace)
	}
}

// heldOpener keeps the rest of a line that starts a piece from reading as a
// block opener, or as a command the host runs.
func heldOpener(rest string) string {
	// The first byte decides, so a long line is not read again at every cut.
	if trimmed := strings.TrimLeft(rest, blank); trimmed != "" &&
		(strings.IndexByte(">#-*+_=/", trimmed[0]) >= 0 || startsOrderedList(trimmed)) {
		return zeroWidthSpace
	}
	return ""
}

func lastInk(before byte, token string) byte {
	if inked := strings.TrimRight(token, blanks); inked != "" {
		return inked[len(inked)-1]
	}
	return before
}

// boundary marks a cut before text[i] in the middle of a line.
func (d *splitDoc) boundary(text string, i int, ink byte) {
	if i == 0 || text[i-1] == '\n' {
		return
	}
	c := cut{level: cutToken, opener: heldOpener(text[i:])}
	// A piece that ends in what a delimiter row ends in could make a table of
	// its last two lines.
	if strings.IndexByte("|-:", ink) >= 0 {
		c.closer = zeroWidthSpace
	}
	d.mark(c)
}

// span writes a code span on one line, which renders as its line breaks would.
// A cut inside it closes the span and reopens it; a span with a backtick run
// too long to cut around becomes escaped text.
func (d *splitDoc) span(span string) {
	n := runLen(span, '`')
	content := span[n : len(span)-n]
	if n > maxSplitDelim || maxCharRun(content, '`') > maxSplitDelim {
		d.escaped(content)
		return
	}
	delim := span[:n]
	content = strings.ReplaceAll(content, newline, blank)
	d.out.WriteString(delim)
	for at, r := range content {
		d.insideSpan(delim, content[:at], r)
		d.out.WriteRune(r)
	}
	d.out.WriteString(delim)
}

// escaped writes a code span's content as escaped text, which may start a line.
func (d *splitDoc) escaped(content string) {
	text := breakTableRow(LinkLabel(content))
	d.out.WriteString(heldOpener(text))
	d.prose(text)
}

// insideSpan marks the cut between before and the rune after it, unless both
// belong to one backtick run. A space keeps the delimiter off a run it would
// otherwise lengthen.
func (d *splitDoc) insideSpan(delim, before string, next rune) {
	ticked := strings.HasSuffix(before, "`")
	if before == "" || (ticked && next == '`') {
		return
	}
	c := cut{level: cutInside, closer: delim, opener: delim}
	if ticked {
		c.closer = blank + delim
	}
	if next == '`' {
		c.opener = delim + blank
	}
	d.mark(c)
}

// link writes a link, keeping it whole unless it alone overflows a piece; even
// then only its label is cut, and no escape in it is torn apart.
func (d *splitDoc) link(link string) {
	end := labelEnd(link)
	escaped := false
	for at, r := range link[:end] {
		if at > 0 && !escaped {
			d.mark(cut{level: cutInside, opener: heldOpener(link[at:])})
		}
		escaped = !escaped && r == '\\'
		d.out.WriteRune(r)
		d.holdMention(link, at)
	}
	d.out.WriteString(link[end:])
}

// labelEnd is where a link's label ends: at its first unescaped bracket.
func labelEnd(link string) int {
	for j := 0; j < len(link); j++ {
		switch link[j] {
		case '\\':
			j++
		case ']':
			return j
		}
	}
	return len(link)
}

// What a token of a prose line is.
const (
	tokenText = iota
	tokenSpan
	tokenLink
)

// token reads the next unit of prose from i: an escape, a code span or a run
// of backticks, a link, a tag, an entity, or one rune.
func token(s string, i int) (kind, end int) {
	switch s[i] {
	case '`':
		return tickToken(s, i)
	case '[':
		if end := linkEnd(s, i); end > i {
			return tokenLink, end
		}
	}
	return tokenText, textEnd(s, i)
}

// tickToken is the code span at i, or the backtick run there that opens none.
func tickToken(s string, i int) (kind, end int) {
	n := runLen(s[i:], '`')
	if at := findClosingTickRun(s, i+n, n); at >= 0 {
		return tokenSpan, at + n
	}
	return tokenText, i + n
}

// textEnd is the end of the escape, tag, entity, or rune at i.
func textEnd(s string, i int) int {
	end := 0
	switch s[i] {
	case '\\':
		end = escapeEnd(s, i)
	case '<':
		end = tagEnd(s, i)
	case '&':
		end = entityEnd(s, i)
	}
	if end > i {
		return end
	}
	_, size := utf8.DecodeRuneInString(s[i:])
	return i + size
}

// escapeEnd is the end of the backslash escape at i, else 0.
func escapeEnd(s string, i int) int {
	if i+1 < len(s) && s[i+1] < utf8.RuneSelf && s[i+1] != '\n' {
		return i + 2
	}
	return 0
}

// linkEnd is the end of the `[label][ref]` or `[label](url)` at i, else 0. A
// label of any length counts: the scan stops at the next bracket, so reading
// every one of them stays linear.
func linkEnd(s string, i int) int {
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '\n', '[', '`':
			return 0
		case ']':
			return targetEnd(s[:min(len(s), j+maxAtomScan)], j+1)
		}
	}
	return 0
}

// targetEnd is the end of the `[ref]` or `(url)` at i, else 0.
func targetEnd(s string, i int) int {
	if i >= len(s) || (s[i] != '(' && s[i] != '[') {
		return 0
	}
	closer := byte(']')
	if s[i] == '(' {
		closer = ')'
	}
	k := strings.IndexByte(s[i+1:], closer)
	if k < 0 || strings.ContainsAny(s[i+1:i+1+k], "`\n") {
		return 0
	}
	return i + k + 2
}

// tagEnd is the end of the HTML tag or one-line comment at i, else 0.
func tagEnd(s string, i int) int {
	line, _, _ := strings.Cut(s[i:min(len(s), i+maxAtomScan)], newline)
	closer := ">"
	switch {
	case strings.HasPrefix(line, htmlOpen):
		closer = htmlClose
	case len(line) < 2 || (line[1] != '/' && !isHandleByte(line[1])):
		return 0
	}
	if at := strings.Index(line, closer); at >= 0 && !strings.Contains(line[:at], "`") {
		return i + at + len(closer)
	}
	return 0
}

// entityEnd is the end of the character reference at i, such as `&lt;`, else 0.
func entityEnd(s string, i int) int {
	for j := i + 1; j < min(len(s), i+maxEntity); j++ {
		switch {
		case s[j] == ';':
			return j + 1
		case s[j] != '#' && !isHandleByte(s[j]):
			return 0
		}
	}
	return 0
}
