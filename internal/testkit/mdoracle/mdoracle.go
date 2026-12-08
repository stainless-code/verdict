// Package mdoracle proves that a renderer leaves no stored text live in the
// Markdown it writes. A test puts a [Poisons] value into every string of a
// renderer's input and asks [Live] about the result. The architecture guard
// lists the files that write Markdown and the test that sweeps each one.
//
// [Live] reads Markdown the way CommonMark and GFM do for the constructs
// verdict writes. It shares no code with the sanitizers it judges. It only
// looks for the markers the poisons carry, so a renderer's own headings, links,
// and collapsed blocks pass.
package mdoracle

import (
	"reflect"
	"regexp"
	"strings"
)

// Marker is in every poison, so a sweep can prove that the stored text reached
// the output at all.
const Marker = "evil"

// Poisons are stored values that become live Markdown when written as they are.
func Poisons() []string {
	const live = "<evil-tag> ![evil](https://evil.test/i) [evil](https://evil.test/l) <https://evil.test/a> @evilbob"
	return []string{
		"`p` " + live,
		// Short enough to survive a renderer's cut to a few characters.
		"<evil> `",
		// Closes the fence a renderer wrapped it in, if the fence is no longer.
		"<evil-tag>\n```\n" + live,
		"``<evil-tag>`` " + live + " `\\",
		"a <evil-tag>\n```\n~~~\n" + live,
		"t`\n<!--evil\n[ev-1]: https://evil.test/d\n" + live,
		"-->\n</details>\n" + live + "\n| a |\n|---|\n| `x|<evil-tag>` |",
		// A line that starts with a slash is a quick action on GitLab.
		"/evil approve\n/evil merge",
	}
}

var (
	definition = regexp.MustCompile(`^\[(\\.|[^\\\[\]])*\]:\s*<?https://evil`)
	delimiter  = regexp.MustCompile(`^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$`)
	// resolved is a reference definition: it renders nothing, so what its one
	// destination spells is inert unless it points where the poison does.
	resolved = regexp.MustCompile(`^\[(\\.|[^\\\[\]])*\]:\s*\S+$`)
	// destination is a link's destination, the one-token kind a renderer
	// builds.
	destination = regexp.MustCompile("^\\]\\([^()\\s<>`]*\\)")
	htmlStart   = regexp.MustCompile(`^(<details|</details|<summary)`)
	listMarker  = regexp.MustCompile(`^([-*+]|\d{1,9}[.)])(\s|$)`)
)

const (
	commentOpen  = "<!--"
	commentClose = "-->"
	space        = " "
	// codeIndent is the indentation that makes a line indented code.
	codeIndent = 4
	// fenceMin is the shortest run that opens a fence.
	fenceMin = 3
)

type reader struct {
	fence       string
	fenceIndent int
	fenceQuotes int
	comment     bool
	html        bool
	listed      bool
	indented    bool
	blank       bool
}

// Live names the first live syntax a poison left outside code, with its line,
// or "".
func Live(body string) string {
	lines := strings.Split(body, "\n")
	rows := tableRows(lines)
	r := &reader{blank: true}
	for i, line := range lines {
		if bad := r.read(line, rows[i]); bad != "" {
			return bad + " in " + line
		}
	}
	return ""
}

func (r *reader) read(line string, row bool) string {
	rest, quotes := unquote(line)
	text := strings.TrimLeft(rest, space)
	indent := len(rest) - len(text)
	wasBlank := r.blank
	r.blank = text == ""
	if r.fence != "" && r.inFence(text, indent, quotes) {
		return ""
	}
	switch {
	case r.comment:
		return r.closeComment(rest)
	case strings.HasPrefix(line, "/"+Marker):
		return "quick action"
	case text == "":
		r.html, r.indented = false, false
		return ""
	case r.html:
		return rawOffence(rest)
	}
	r.indented = indent >= codeIndent && !r.listed && (wasBlank || r.indented)
	if r.indented {
		return ""
	}
	r.list(text, indent, wasBlank)
	return r.block(contained(text), indent, quotes, row)
}

// inFence reads a line while a fence is open, and reports whether the line
// belongs to it: a fence ends with the quote or list item that holds it.
func (r *reader) inFence(text string, indent, quotes int) bool {
	if quotes < r.fenceQuotes || (r.listed && text != "" && indent < r.fenceIndent) {
		r.fence = ""
		return false
	}
	// Only blanks may follow a closing run.
	if indent < r.fenceIndent+codeIndent && strings.HasPrefix(text, r.fence) &&
		strings.Trim(strings.TrimLeft(text, r.fence[:1]), " \t") == "" {
		r.fence = ""
	}
	return true
}

// list tracks whether a list item may hold the lines that follow.
func (r *reader) list(text string, indent int, wasBlank bool) {
	if listMarker.MatchString(text) {
		r.listed = true
	} else if indent == 0 && wasBlank {
		r.listed = false
	}
}

// closeComment reads a line of an HTML comment block: what follows the closer
// is raw HTML.
func (r *reader) closeComment(text string) string {
	_, after, closed := strings.Cut(text, commentClose)
	r.comment = !closed
	return rawOffence(after)
}

// block reads a line that starts outside every block.
func (r *reader) block(text string, indent, quotes int, row bool) string {
	switch {
	case strings.HasPrefix(text, commentOpen):
		return r.openComment(text)
	case fenceRun(text) != "":
		r.fence, r.fenceIndent, r.fenceQuotes = fenceRun(text), indent, quotes
		return ""
	case htmlStart.MatchString(text):
		r.html = true
		return rawOffence(text)
	case definition.MatchString(text):
		return "reference definition"
	case resolved.MatchString(text):
		return ""
	case row:
		return rowOffence(text)
	default:
		return inlineOffence(text)
	}
}

func (r *reader) openComment(text string) string {
	if strings.HasPrefix(text, commentOpen+Marker) {
		return commentOpen + Marker
	}
	r.comment = true
	return r.closeComment(text)
}

func rowOffence(row string) string {
	for _, cell := range cells(row) {
		if bad := inlineOffence(cell); bad != "" {
			return bad
		}
	}
	return ""
}

func unquote(line string) (rest string, quotes int) {
	for {
		trimmed := strings.TrimLeft(line, space)
		if len(line)-len(trimmed) >= codeIndent || !strings.HasPrefix(trimmed, ">") {
			return line, quotes
		}
		line = strings.TrimPrefix(trimmed[1:], space)
		quotes++
	}
}

// contained is text after its list markers.
func contained(text string) string {
	for listMarker.MatchString(text) {
		text = strings.TrimLeft(listMarker.ReplaceAllString(text, ""), space)
	}
	return text
}

func fenceRun(text string) string {
	for _, marker := range []string{"`", "~"} {
		run := len(text) - len(strings.TrimLeft(text, marker))
		if run >= fenceMin && (marker == "~" || !strings.Contains(text[run:], marker)) {
			return text[:run]
		}
	}
	return ""
}

// rawOffence reads an HTML block, where code spans and escapes mean nothing.
func rawOffence(text string) string {
	for _, bad := range []string{"<evil", commentOpen + Marker, "<https://evil", "@evil"} {
		if strings.Contains(text, bad) {
			return bad
		}
	}
	return ""
}

func inlineOffence(text string) string {
	live := outsideCode(text)
	for _, bad := range []string{"<evil", commentOpen + Marker, "<https://evil", "](https://evil", "![evil", "@evil", "`"} {
		if strings.Contains(live, bad) {
			return bad
		}
	}
	return ""
}

// outsideCode blanks code spans and backslash escapes. A backtick it keeps has
// no partner on its line, so a later fragment could pair with it.
func outsideCode(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); {
		shown, next := inlineToken(text, i)
		b.WriteString(shown)
		i = next
	}
	return b.String()
}

// inlineToken is what a reader of text sees of the token at i, and where the
// token ends.
func inlineToken(text string, i int) (shown string, next int) {
	switch {
	case text[i] == '\\' && i+1 < len(text) && isPunct(text[i+1]):
		return space, i + 2
	case text[i] == '`':
		return spanToken(text, i)
	// A destination is not text: what it spells is never shown.
	case destination.MatchString(text[i:]) && !strings.HasPrefix(text[i:], "](https://evil"):
		return "]()", i + len(destination.FindString(text[i:]))
	default:
		return text[i : i+1], i + 1
	}
}

func spanToken(text string, i int) (shown string, next int) {
	run := ticksAt(text, i)
	if end := closingTicks(text, i+run, run); end >= 0 {
		return space, end
	}
	return text[i : i+run], i + run
}

func ticksAt(text string, i int) int {
	n := 0
	for i+n < len(text) && text[i+n] == '`' {
		n++
	}
	return n
}

// closingTicks is the offset after the next run of run backticks, or -1.
func closingTicks(text string, from, run int) int {
	for i := from; i < len(text); i++ {
		if text[i] != '`' {
			continue
		}
		n := ticksAt(text, i)
		if n == run {
			return i + n
		}
		i += n - 1
	}
	return -1
}

func isPunct(c byte) bool {
	return strings.IndexByte("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", c) >= 0
}

// tableRows marks the lines GFM splits into cells before it reads code spans.
func tableRows(lines []string) []bool {
	rows := make([]bool, len(lines))
	for i := 1; i < len(lines); i++ {
		rest, _ := unquote(lines[i])
		above, _ := unquote(lines[i-1])
		// Without a pipe the line is a setext underline or a thematic break.
		if !delimiter.MatchString(rest) || !strings.Contains(rest, "|") || strings.TrimSpace(above) == "" {
			continue
		}
		rows[i-1] = true
		for j := i + 1; j < len(lines) && strings.TrimSpace(lines[j]) != ""; j++ {
			rows[j] = true
		}
	}
	return rows
}

func cells(row string) []string {
	var out []string
	start := 0
	for i := 0; i < len(row); i++ {
		switch row[i] {
		case '\\':
			i++
		case '|':
			out = append(out, row[start:i])
			start = i + 1
		}
	}
	return append(out, row[start:])
}

// Fill puts value into every exported string reachable from the pointer, so a
// field added to a renderer's input is poisoned without a change here. A nil
// pointer, an empty slice, and an empty map get one element.
func Fill(pointer any, value string) {
	fill(reflect.ValueOf(pointer).Elem(), value, map[reflect.Type]int{})
}

func fill(v reflect.Value, value string, seen map[reflect.Type]int) {
	if !v.CanSet() {
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(value)
	case reflect.Pointer:
		fillPointer(v, value, seen)
	case reflect.Struct:
		for _, field := range v.Fields() {
			fill(field, value, seen)
		}
	case reflect.Slice:
		fillSlice(v, value, seen)
	case reflect.Map:
		fillMap(v, value, seen)
	case reflect.Interface:
		fillInterface(v, value)
	default:
	}
}

// fillPointer stops at the second level of a type that points at itself.
func fillPointer(v reflect.Value, value string, seen map[reflect.Type]int) {
	elem := v.Type().Elem()
	if seen[elem] > 1 {
		return
	}
	if v.IsNil() {
		v.Set(reflect.New(elem))
	}
	seen[elem]++
	fill(v.Elem(), value, seen)
	seen[elem]--
}

func fillSlice(v reflect.Value, value string, seen map[reflect.Type]int) {
	if v.Len() == 0 {
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
	}
	for i := range v.Len() {
		fill(v.Index(i), value, seen)
	}
}

func fillMap(v reflect.Value, value string, seen map[reflect.Type]int) {
	if v.Type().Key().Kind() != reflect.String {
		return
	}
	item := reflect.New(v.Type().Elem()).Elem()
	fill(item, value, seen)
	v.Set(reflect.MakeMap(v.Type()))
	v.SetMapIndex(reflect.ValueOf(value).Convert(v.Type().Key()), item)
}

func fillInterface(v reflect.Value, value string) {
	if v.NumMethod() == 0 && v.IsNil() {
		v.Set(reflect.ValueOf(value))
	}
}
