package untrusted

import (
	"strings"
)

const (
	newline = "\n"
	// blanks is what Markdown reads as indentation.
	blanks = " \t"
)

// Markdown sanitizes untrusted text that keeps its own lines: paragraphs,
// lists, and fenced code blocks survive, and everything outside code is
// neutralized the way [InlineProse] neutralizes one line.
//
// The result stands as a block of its own: put it at column zero, after a
// blank line or at the start of a body, never after a prefix on its first
// line. It leaves nothing open for the block that follows it. Every fence sits
// at column zero, so no list item or quote can end it early, and no line can
// turn the line above it into a table, whose cells split on `|` before code
// spans are read.
func Markdown(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", newline), "\r", newline)
	var w documentWriter
	for line := range strings.SplitSeq(s, newline) {
		w.line(strings.Map(plainRune, line))
	}
	return w.finish()
}

// plainRune maps a control, separator, or bidi rune to a space, keeping tabs.
func plainRune(r rune) rune {
	if r != '\t' && isInlineSpace(r) {
		return ' '
	}
	return r
}

// documentWriter is [Markdown]'s line-by-line state: the fence it is inside.
type documentWriter struct {
	open  fenceBlock
	lines []string
}

func (w *documentWriter) line(line string) {
	if w.open.run != "" {
		body := dedent(line, w.open.indent)
		if w.open.closedBy(body) {
			w.lines = append(w.lines, w.open.run)
			w.open = fenceBlock{}
			return
		}
		w.lines = append(w.lines, body)
		return
	}
	if block, ok := openingFence(line); ok {
		w.open = block
		w.lines = append(w.lines, block.run+safeInfo(block.info))
		return
	}
	w.lines = append(w.lines, proseLine(line))
}

func (w *documentWriter) finish() string {
	if w.open.run != "" {
		w.lines = append(w.lines, w.open.run)
	}
	return strings.TrimRight(strings.Join(w.lines, newline), newline)
}

// proseLine sanitizes one line outside a fence, keeping its indentation.
func proseLine(line string) string {
	rest := strings.TrimLeft(line, blanks)
	if rest == "" {
		return ""
	}
	return line[:len(line)-len(rest)] + breakTableRow(inlineSpans(rest))
}

// breakTableRow escapes a line that could be a table's delimiter row, on its
// own or after the quote and list markers that hold it.
func breakTableRow(line string) string {
	at := 0
	if !isDelimiterRow(line) {
		at = len(line) - len(afterContainers(line))
		if !isDelimiterRow(line[at:]) {
			return line
		}
	}
	at += len(line[at:]) - len(strings.TrimLeft(line[at:], blanks))
	return line[:at] + `\` + line[at:]
}

// isDelimiterRow reports a line made only of what a delimiter row is made of.
// A run of dashes alone is a rule or a heading underline, not a table.
func isDelimiterRow(line string) bool {
	return strings.Trim(line, "|-: \t") == "" &&
		strings.Contains(line, "-") && strings.ContainsAny(line, "|:")
}

// afterContainers is line past its quote and list markers.
func afterContainers(line string) string {
	for {
		rest := strings.TrimLeft(line, blanks)
		switch {
		case strings.HasPrefix(rest, ">"):
			line = rest[1:]
		case len(rest) > 1 && strings.IndexByte("-*+", rest[0]) >= 0 && rest[1] == ' ':
			line = rest[2:]
		case startsOrderedList(rest):
			_, line, _ = strings.Cut(rest, " ")
		default:
			return rest
		}
	}
}

// fenceBlock is one open fenced code block.
type fenceBlock struct {
	run    string
	info   string
	indent int
}

// openingFence reads line as a fence opener at any indentation, which covers a
// fence nested in a list item.
func openingFence(line string) (fenceBlock, bool) {
	rest := strings.TrimLeft(line, blanks)
	if rest == "" || (rest[0] != '`' && rest[0] != '~') {
		return fenceBlock{}, false
	}
	n := runLen(rest, rest[0])
	info := strings.TrimSpace(rest[n:])
	if n < fenceRunMin || (rest[0] == '`' && strings.Contains(info, "`")) {
		return fenceBlock{}, false
	}
	return fenceBlock{run: rest[:n], info: info, indent: len(line) - len(rest)}, true
}

// closedBy reports whether line, already dedented by the block's indent,
// closes it.
func (b fenceBlock) closedBy(line string) bool {
	return fenceCloses(line, b.run[0], len(b.run))
}

// dedent strips up to indent leading spaces or tabs.
func dedent(line string, indent int) string {
	i := 0
	for i < indent && i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return line[i:]
}

// safeInfo keeps a fence's language word, and drops anything else.
func safeInfo(info string) string {
	word, _, _ := strings.Cut(info, " ")
	for i := range len(word) {
		if !isHandleByte(word[i]) && strings.IndexByte("_+.#:", word[i]) < 0 {
			return ""
		}
	}
	return word
}
