package handoff

import (
	"fmt"
	"strings"

	"github.com/stainless-code/verdict/internal/untrusted"
)

func render(d *Data) []string {
	lines := []string{
		"# handoff: " + untrusted.InlineProse(d.Bundle),
		"",
		scopeLine(d),
		"",
		"> " + d.Caution,
	}
	for i := range d.Rows {
		lines = append(lines, rowLines(&d.Rows[i])...)
	}
	return lines
}

func scopeLine(d *Data) string {
	above := "at or above " + untrusted.InlineProse(d.Floor)
	if d.Floor == FloorOff {
		above = "with no severity floor"
	}
	line := fmt.Sprintf("%d open inline finding(s) %s", d.Count, above)
	if len(d.Paths) > 0 {
		line += " under " + untrusted.InlineProse(strings.Join(d.Paths, ", "))
	}
	return line + "."
}

func rowLines(r *Row) []string {
	lines := []string{
		"",
		"## " + untrusted.InlineProse(r.Sig) + " — " + untrusted.InlineProse(r.Severity) + ", " + untrusted.InlineProse(r.Locator),
		"",
		"- rigor: " + untrusted.InlineProse(r.Rigor),
		"- kb: " + joinOrNone(r.KBRules),
		"- verify: " + verifyOf(r),
		"",
		"fix: " + untrusted.InlineProse(r.FixText),
	}
	if r.Suggestion != nil {
		lines = append(lines, "", "suggested code:", "")
		lines = append(lines, codeLines(*r.Suggestion)...)
	}
	lines = append(lines, "")
	if r.BriefText == "" {
		return append(lines, "brief: none stored")
	}
	return append(lines, briefLines(r.BriefText)...)
}

func briefLines(brief string) []string {
	ticks := untrusted.FenceFor(brief, 0)
	lines := append([]string{ticks + "text"}, splitLines(brief)...)
	return append(lines, ticks)
}

// splitLines splits at every line ending Markdown reads, a lone CR included.
func splitLines(text string) []string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", newline), "\r", newline)
	return strings.Split(strings.TrimRight(text, newline), newline)
}

// codeIndent opens each line of a suggestion: four spaces make a markdown
// indented code block, which renders the code exactly (markdown strips the
// indent) and which no backtick run inside the code can close.
const codeIndent = "    "

const newline = "\n"

func codeLines(code string) []string {
	split := splitLines(code)
	out := make([]string, 0, len(split))
	for _, line := range split {
		if strings.TrimSpace(line) == "" {
			out = append(out, "")
			continue
		}
		out = append(out, codeIndent+line)
	}
	return out
}

func verifyOf(r *Row) string {
	if r.VerifyCmd == nil || *r.VerifyCmd == "" {
		return "none recorded"
	}
	return untrusted.CodeSpan(*r.VerifyCmd)
}

func joinOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return untrusted.InlineProse(strings.Join(items, ", "))
}
