package untrusted

import (
	"strings"
)

const (
	newline = "\n"
	blanks  = " \t"
)

// Markdown sanitizes untrusted text that keeps its own lines: paragraphs,
// lists, and fenced code blocks survive, and everything outside code is
// neutralized the way [InlineProse] neutralizes one line.
func Markdown(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", newline), "\r", newline)
	var w documentWriter
	for line := range strings.SplitSeq(s, newline) {
		w.line(strings.Map(plainRune, line))
	}
	return w.finish()
}

func plainRune(r rune) rune {
	if r != '\t' && isInlineSpace(r) {
		return ' '
	}
	return r
}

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

func proseLine(line string) string {
	rest := strings.TrimLeft(line, blanks)
	if rest == "" {
		return ""
	}
	return line[:len(line)-len(rest)] + breakTableRow(inlineSpans(rest))
}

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

func isDelimiterRow(line string) bool {
	return strings.Trim(line, "|-: \t") == "" &&
		strings.Contains(line, "-") && strings.ContainsAny(line, "|:")
}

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

type fenceBlock struct {
	run    string
	info   string
	indent int
}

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

func (b fenceBlock) closedBy(line string) bool {
	return fenceCloses(line, b.run[0], len(b.run))
}

func dedent(line string, indent int) string {
	i := 0
	for i < indent && i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return line[i:]
}

func safeInfo(info string) string {
	word, _, _ := strings.Cut(info, " ")
	for i := range len(word) {
		if !isHandleByte(word[i]) && strings.IndexByte("_+.#:", word[i]) < 0 {
			return ""
		}
	}
	return word
}
