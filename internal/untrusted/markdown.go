package untrusted

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/fence"
)

const (
	htmlLT      = "&lt;"
	ellipsis    = "…"
	evRefPrefix = "[ev-"
	hrMinRun    = 3
	maxListDigs = 9
	escapedTick = "\\`"
)

// InlineProse sanitizes untrusted text for a single-line Markdown context.
// It flattens line breaks, control runes, and bidi controls, preserves balanced
// one- and two-backtick inline code spans, and neutralizes HTML, comments,
// fences, Markdown links/images, @mentions, and a leading quick action outside
// those code spans.
//
// The result leaves nothing open for text that follows it: every backtick
// outside a span is escaped, and it never ends in an escaping backslash. So
// two results, or a result and a [CodeSpan] or [LinkLabel], stay safe when a
// line joins them with a plain separator such as a space or ` — `. The
// separator must not be empty, which would merge adjacent backtick runs.
// Cutting a result, or placing it where Markdown is not parsed (inside an HTML
// block), voids that: cap the input, never the output.
func InlineProse(s string) string {
	return inlineSpans(flattenInline(s))
}

// inlineSpans is [InlineProse] over text that is already one line: it keeps
// the line's own spacing.
func inlineSpans(flat string) string {
	var out strings.Builder
	out.Grow(len(flat))
	// A line that starts with a slash is a quick action on GitLab. The escape
	// renders as the slash alone.
	if strings.HasPrefix(flat, "/") {
		out.WriteByte('\\')
	}
	for i := 0; i < len(flat); {
		if flat[i] != '`' {
			next := strings.IndexByte(flat[i:], '`')
			if next < 0 {
				writeSanitizedProse(&out, flat[i:])
				break
			}
			writeSanitizedProse(&out, flat[i:i+next])
			i += next
			continue
		}
		i = writeBacktickSegment(&out, flat, i)
	}
	return closeBackslash(out.String())
}

// closeBackslash completes a lone trailing backslash, which would escape
// whatever the caller appends: an escaped opening backtick turns the next
// span's content into prose.
func closeBackslash(s string) string {
	if !isEscaped(s, len(s)) {
		return s
	}
	return s + `\`
}

// Paragraph sanitizes untrusted text as one standalone Markdown paragraph.
// In addition to [InlineProse], it escapes any leading Markdown block opener
// so the paragraph cannot forge a callout, heading, list, or thematic break.
func Paragraph(s string) string {
	line := InlineProse(s)
	if line == "" {
		return ""
	}
	if startsBlockOpener(line) {
		return `\` + line
	}
	return line
}

// HTMLCommentLine sanitizes untrusted text for one line inside an HTML
// comment. It flattens line breaks and bidi controls, breaks every `--`
// sequence, and strips leading `>`/`->` and trailing `-` so HTML5 comment
// closure is impossible.
func HTMLCommentLine(s string) string {
	flat := flattenInline(s)
	if flat == "" {
		return ""
	}
	broken := breakDoubleDash(flat)
	for {
		prev := broken
		broken = strings.TrimLeft(broken, ">")
		broken = strings.TrimPrefix(broken, "->")
		broken = strings.TrimRight(broken, "-")
		broken = strings.TrimSpace(broken)
		if broken == prev {
			break
		}
	}
	return broken
}

// CodeSpan wraps untrusted text as an inline Markdown code span after
// flattening line breaks, controls, and bidi overrides. The delimiter uses a
// backtick run longer than any run inside the content.
func CodeSpan(s string) string {
	flat := flattenInline(s)
	if flat == "" {
		// Two adjacent delimiters would be one unmatched run of two, which
		// pairs with a later one; a span holding a space is closed.
		return "` `"
	}
	delim := strings.Repeat("`", maxCharRun(flat, '`')+1)
	if flat[0] == '`' || flat[len(flat)-1] == '`' {
		return delim + " " + flat + " " + delim
	}
	return delim + flat + delim
}

// LinkLabel sanitizes untrusted text for the label inside `[label][ev-N]`,
// escaping brackets, HTML openers, fence runs, and @mentions so it cannot
// break out of the reference link.
func LinkLabel(s string) string {
	flat := flattenInline(s)
	if flat == "" {
		return ""
	}
	flat = fence.BreakRuns(fence.BreakRuns(flat, '`'), '~')
	var out strings.Builder
	out.Grow(len(flat))
	for i := 0; i < len(flat); {
		switch flat[i] {
		case '\\', '[', ']', '`':
			out.WriteByte('\\')
			out.WriteByte(flat[i])
			i++
		case '<':
			out.WriteString(htmlLT)
			i++
		case '@':
			if opensMention(flat, i) {
				i = copyMention(&out, flat, i)
			} else {
				out.WriteByte('@')
				i++
			}
		default:
			out.WriteByte(flat[i])
			i++
		}
	}
	return out.String()
}

// EscapeURLPath percent-encodes each slash-delimited segment of p while
// preserving `/` separators, and also escapes `(` and `)` so the URL stays
// valid in both reference and inline Markdown links.
func EscapeURLPath(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		esc := url.PathEscape(seg)
		esc = strings.ReplaceAll(esc, "(", "%28")
		esc = strings.ReplaceAll(esc, ")", "%29")
		parts[i] = esc
	}
	return strings.Join(parts, "/")
}

// FenceFor returns a backtick fence at least minLen long (clamped to 3) and
// strictly longer than any backtick run in body.
func FenceFor(body string, minLen int) string {
	n := max(minLen, fenceRunMin)
	if longest := maxCharRun(body, '`'); longest >= n {
		n = longest + 1
	}
	return strings.Repeat("`", n)
}

// CapRunes truncates s to at most maxRunes Unicode runes, appending `…` when
// truncated.
func CapRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return ellipsis
	}
	count := 0
	for idx := range s {
		if count == maxRunes-1 {
			return s[:idx] + ellipsis
		}
		count++
	}
	return s
}

// writeBacktickSegment writes the code span a backtick run opens, or the run
// as literal text. It must agree with Markdown about which backticks delimit a
// span: text this pass left raw, believing it was code, would otherwise render
// as a link, an image, or HTML. So a run that opens no span here is written so
// it can open none, in this text or the text a caller appends: an unmatched
// run, a fence-length run, and what is left of a run whose first backtick is
// escaped, backtick by backtick escaped.
func writeBacktickSegment(out *strings.Builder, flat string, i int) int {
	run := runLen(flat[i:], '`')
	switch {
	case isEscaped(flat, i):
		out.WriteByte('`')
		out.WriteString(strings.Repeat(escapedTick, run-1))
	case run >= fenceRunMin:
		out.WriteString(strings.Repeat(escapedTick, run))
	default:
		if closeIdx := findClosingTickRun(flat, i+run, run); closeIdx > i {
			out.WriteString(fence.Safe(flat[i : closeIdx+run]))
			return closeIdx + run
		}
		out.WriteString(strings.Repeat(escapedTick, run))
	}
	return i + run
}

func findClosingTickRun(s string, from, want int) int {
	for i := from; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		run := runLen(s[i:], '`')
		if run == want {
			return i
		}
		i += run
	}
	return -1
}

func writeSanitizedProse(out *strings.Builder, chunk string) {
	chunk = fence.BreakRuns(chunk, '~')
	for i := 0; i < len(chunk); {
		if adv := writeNeutralizedPair(out, chunk[i:]); adv > 0 {
			i += adv
			continue
		}
		if chunk[i] == '@' && opensMention(chunk, i) {
			i = copyMention(out, chunk, i)
			continue
		}
		out.WriteByte(chunk[i])
		i++
	}
}

func writeNeutralizedPair(out *strings.Builder, rest string) int {
	if rest[0] == '<' {
		out.WriteString(htmlLT)
		return 1
	}
	if startsEvRef(rest) {
		out.WriteByte('[')
		out.WriteString(zeroWidthSpace)
		return 1
	}
	if len(rest) < 2 {
		return 0
	}
	switch rest[:2] {
	case "][", "![":
		out.WriteByte(rest[0])
		out.WriteString(zeroWidthSpace)
		return 1
	case "](", "]:":
		out.WriteByte(rest[0])
		out.WriteString(zeroWidthSpace)
		out.WriteByte(rest[1])
		return 2
	default:
		return 0
	}
}

func startsEvRef(rest string) bool {
	if len(rest) <= len(evRefPrefix)+1 || !strings.EqualFold(rest[:len(evRefPrefix)], evRefPrefix) {
		return false
	}
	j := len(evRefPrefix)
	for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
		j++
	}
	return j > len(evRefPrefix) && j < len(rest) && rest[j] == ']'
}

func flattenInline(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	lastSpace := true
	for _, r := range s {
		if isInlineSpace(r) {
			if !lastSpace {
				out.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		out.WriteRune(r)
		lastSpace = false
	}
	return strings.TrimRight(out.String(), " ")
}

func isInlineSpace(r rune) bool {
	if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
		return true
	}
	return core.IsLineBreak(r) || core.IsBidiControl(r)
}

func startsBlockOpener(s string) bool {
	switch s[0] {
	case '>', '#':
		return true
	case '-', '*', '+':
		if len(s) == 1 || s[1] == ' ' {
			return true
		}
		return isThematicBreak(s, s[0])
	case '_':
		return isThematicBreak(s, '_')
	}
	return startsOrderedList(s)
}

func isThematicBreak(s string, ch byte) bool {
	count := 0
	for i := range len(s) {
		switch s[i] {
		case ch:
			count++
		case ' ':
		default:
			return false
		}
	}
	return count >= hrMinRun
}

func startsOrderedList(s string) bool {
	digits := 0
	for digits < len(s) && digits < maxListDigs && s[digits] >= '0' && s[digits] <= '9' {
		digits++
	}
	if digits == 0 || digits >= len(s) {
		return false
	}
	if s[digits] != '.' && s[digits] != ')' {
		return false
	}
	return digits+1 == len(s) || s[digits+1] == ' '
}

func breakDoubleDash(s string) string {
	if !strings.Contains(s, "--") {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	prevDash := false
	for i := range len(s) {
		if s[i] == '-' {
			if prevDash {
				out.WriteString(zeroWidthSpace)
			}
			out.WriteByte('-')
			prevDash = true
			continue
		}
		out.WriteByte(s[i])
		prevDash = false
	}
	return out.String()
}

func maxCharRun(s string, ch byte) int {
	best, run := 0, 0
	for i := range len(s) {
		if s[i] == ch {
			run++
			best = max(best, run)
			continue
		}
		run = 0
	}
	return best
}

// LinkURL returns raw as the destination of an inline or reference link, or ""
// when it is not a plain http(s) URL. It encodes what would end the
// destination early.
func LinkURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
		strings.IndexFunc(raw, isInlineSpace) >= 0 {
		return ""
	}
	return strings.NewReplacer(
		"(", "%28", ")", "%29", "<", "%3C", ">", "%3E", "`", "%60", `\`, "%5C", `"`, "%22",
	).Replace(raw)
}
