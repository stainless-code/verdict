package demo

import (
	"regexp"
	"slices"
	"strings"
)

// plain is a review's text for a terminal. It is made for a pull request, where
// the host draws the HTML in it. So comments, tags, diagrams and the footer
// about the tool go. Code stays as it is.
func plain(body string) string {
	var p plainText
	for line := range strings.Lines(body) {
		p.add(strings.TrimRight(line, "\r\n"))
	}
	if p.footer > 0 {
		p.out = p.out[:p.footer-1]
	}
	return p.joined()
}

type plainText struct {
	fence   string // the mark that ends the code block at hand
	out     []string
	folded  int  // where the block began that a browser shows folded, or 0
	footer  int  // where the last footer began, or 0
	diagram bool // the code block is one that only a browser draws
	comment bool
	inside  bool // the folded block has more than its title
}

var (
	fenceMark = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")
	onOneLine = regexp.MustCompile(`<!--.*?-->`)
	htmlTag   = regexp.MustCompile(`(?i)</?(?:a|img|details|summary|sub|sup|br|b|i|em|strong|kbd|p|div|span|picture|source|h[1-6])` +
		`(?:\s[^<>]*)?/?>`)
)

func (p *plainText) add(line string) {
	switch mark := fenceMark.FindStringSubmatch(line); {
	case p.fence != "":
		p.code(line)
	case p.comment:
		_, rest, closed := strings.Cut(line, "-->")
		if p.comment = !closed; closed && strings.TrimSpace(rest) != "" {
			p.prose(rest)
		}
	case line == "<!-- verdict-footer -->":
		p.footer = len(p.out) + 1
	case mark != nil:
		p.fence, p.diagram = mark[1], strings.TrimSpace(mark[2]) == "mermaid"
		if !p.diagram {
			p.keep(line)
		}
	default:
		p.prose(line)
	}
}

func (p *plainText) code(line string) {
	if !p.diagram {
		p.keep(line)
	}
	if rest := strings.TrimLeft(strings.TrimSpace(line), p.fence[:1]); rest == "" && strings.Contains(line, p.fence) {
		p.fence = ""
	}
}

func (p *plainText) prose(line string) {
	line, p.comment = drawn(line)
	switch trimmed := strings.TrimSpace(line); {
	case strings.HasPrefix(trimmed, "<details"):
		p.folded, p.inside = len(p.out)+1, false
	case strings.HasPrefix(trimmed, "</details>") && p.folded > 0 && !p.inside:
		p.out = p.out[:p.folded-1] // it held a diagram alone
	}
	isTitle := strings.Contains(line, "<summary")
	shown := basis(outsideCode(line, func(text string) string { return htmlTag.ReplaceAllString(text, "") }))
	if shown == "" && strings.TrimSpace(line) != "" {
		return
	}
	p.text(shown)
	p.inside = p.inside || !isTitle && strings.TrimSpace(shown) != ""
}

// text adds a line of prose, where one empty line in a row is enough. Code
// keeps its own.
func (p *plainText) text(line string) {
	if line != "" || len(p.out) == 0 || p.out[len(p.out)-1] != "" {
		p.out = append(p.out, line)
	}
}

func (p *plainText) keep(line string) {
	p.out = append(p.out, line)
	p.inside = true
}

// drawn is line without its comments. open is true where one goes on after
// it.
func drawn(line string) (shown string, open bool) {
	shown = outsideCode(line, func(text string) string {
		if open {
			return ""
		}
		text = onOneLine.ReplaceAllString(text, "")
		text, _, open = strings.Cut(text, "<!--")
		return text
	})
	return shown, open
}

// outsideCode changes what does not stand between backticks: as many as open a
// span close it, and any others are text.
func outsideCode(line string, change func(text string) string) string {
	var out strings.Builder
	text := 0
	for i := 0; i < len(line); {
		size, code := piece(line[i:])
		if code {
			out.WriteString(change(line[text:i]))
			text = i + size
			out.WriteString(line[i:text])
		}
		i += size
	}
	out.WriteString(change(line[text:]))
	return strings.TrimRight(out.String(), " ")
}

// piece is how much at the start of rest belongs together, and whether it is a
// span of code. An escaped backtick opens none.
func piece(rest string) (size int, code bool) {
	run := len(rest) - len(strings.TrimLeft(rest, "`"))
	switch {
	case rest[0] == '\\':
		return min(2, len(rest)), false
	case run == 0:
		return 1, false
	}
	end := closing(rest[run:], run)
	if end < 0 {
		return run, false
	}
	return run + end, true
}

// closing is where a run of exactly n backticks ends in rest, or -1.
func closing(rest string, n int) int {
	for i := 0; i < len(rest); {
		run := len(rest[i:]) - len(strings.TrimLeft(rest[i:], "`"))
		if run == n {
			return i + run
		}
		i += max(run, 1)
	}
	return -1
}

const basisOf = "> Basis: "

// basis leaves the counts of nothing out, and says what the weakest one means.
func basis(line string) string {
	counts, ok := strings.CutPrefix(line, basisOf)
	if !ok {
		return line
	}
	some := slices.DeleteFunc(strings.Split(counts, " · "), func(count string) bool { return strings.HasPrefix(count, "0 ") })
	for i := range some {
		if strings.HasSuffix(some[i], " said") {
			some[i] += " (the agent's word alone)"
		}
	}
	if len(some) == 0 {
		return ""
	}
	return basisOf + strings.Join(some, " · ")
}

// joined has no empty line and no rule at the end.
func (p *plainText) joined() string {
	lines := p.out
	for len(lines) > 0 && (lines[len(lines)-1] == "" || lines[len(lines)-1] == "---") {
		lines = lines[:len(lines)-1]
	}
	for i, line := range lines {
		// GitHub Actions reads :: as a command, also behind blanks.
		if strings.HasPrefix(strings.TrimSpace(line), "::") {
			lines[i] = "| " + line
		}
	}
	return strings.Join(lines, "\n")
}
