package untrusted

import (
	"strings"
	"testing"
)

// liveBody reads a whole body the way CommonMark does as far as fences, HTML
// comments, and lines go, over join_test.go's line oracle. It names the first
// live syntax outside code, or "". Nothing here comes from the code under
// test. verdict's own tags and its `[label][ev-1]` anchor are the only HTML and
// link it allows.
func liveBody(body string) string {
	var r bodyReader
	for line := range strings.SplitSeq(body, "\n") {
		if bad := r.read(line); bad != "" {
			return bad + " in " + line
		}
	}
	return ""
}

// bodyReader is the block the lines so far left open.
type bodyReader struct {
	fence   string
	comment bool
}

func (r *bodyReader) read(line string) string {
	text := strings.TrimLeft(line, " ")
	shallow := len(line)-len(text) <= 3
	switch {
	case r.fence != "":
		r.closeFence(text, shallow)
	case r.comment:
		_, after, closed := strings.Cut(line, "-->")
		r.comment = !closed
		return liveSyntax(after)
	case shallow && strings.HasPrefix(text, "<!--"):
		r.comment = !strings.Contains(text, "-->")
	case shallow && opensFence(text) != "":
		r.fence = opensFence(text)
	case text == "<details>" || text == "</details>" || text == "<summary>t</summary>":
	case strings.HasPrefix(line, "/"):
		return "quick action"
	default:
		return namedLive(strings.ReplaceAll(liveText(line), "][ev-1]", " "))
	}
	return ""
}

func (r *bodyReader) closeFence(text string, shallow bool) {
	// Only blanks may follow a closing run.
	if shallow && strings.HasPrefix(text, r.fence) &&
		strings.Trim(strings.TrimLeft(text, r.fence[:1]), " \t") == "" {
		r.fence = ""
	}
}

// opensFence is the marker run text opens a fence with, or "".
func opensFence(text string) string {
	for _, marker := range []string{"`", "~"} {
		run := len(text) - len(strings.TrimLeft(text, marker))
		if run >= 3 && (marker == "~" || !strings.Contains(text[run:], marker)) {
			return text[:run]
		}
	}
	return ""
}

// TestBodyOracleReadsCommonMark pins the body oracle on literals.
func TestBodyOracleReadsCommonMark(t *testing.T) {
	t.Parallel()
	for in, wantLive := range map[string]bool{
		"```\n<img>\n```":             false,
		"```\n<img>\n```\n<img>":      true,
		"````\n```\n<img>\n````":      false,
		"<!--\n<img>\n-->":            false,
		"<img>\n-->":                  true,
		"``` a ``` ![x](u)":           true,
		"`a`\n\n<details>\n\n`<img>`": false,
		"a`\n<img>`":                  true,
		"```\n``` `\n<img>\n```":      false,
	} {
		if got := liveBody(in) != ""; got != wantLive {
			t.Errorf("liveBody(%q) live = %v, want %v", in, got, wantLive)
		}
	}
}

func TestMarkdownKeepsStructureAndNeutralizes(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"":                       "",
		"plain\n\n- a\n- b\n":    "plain\n\n- a\n- b",
		"see `a<b>` and <i>":     "see `a<b>` and &lt;i>",
		"```go\nif a<b {}\n```":  "```go\nif a<b {}\n```",
		"  ```\n  <i>\n  ```":    "```\n<i>\n```",
		"- x\n  ```\n<i>\n  ```": "- x\n```\n<i>\n```",
		"```\n<i>":               "```\n<i>\n```",
		"~~~x y\n<i>\n~~~":       "~~~x\n<i>\n~~~",
		"```\"><i>\n```":         "```\n```",
		"a\r<i>":                 "a\n&lt;i>",
		"![x](u)":                "!\u200b[x]\u200b(u)",
		"[x]: http://u":          "[x]\u200b: http://u",
		"a | b\n--|--":           "a | b\n\\--|--",
		"> a|b\n> :-|-":          "> a|b\n> \\:-|-",
		"- a|b\n  -|-":           "- a|b\n  \\-|-",
		"title\n---":             "title\n---",
		"hi @bob":                "hi @\u200bbob",
		"/approve\n  /merge now": "\\/approve\n  \\/merge now",
		"```\n/approve\n```":     "```\n/approve\n```",
		"open ` tick <i>":        "open \\` tick &lt;i>",
	} {
		if got := Markdown(in); got != want {
			t.Errorf("Markdown(%q) = %q, want %q", in, got, want)
		}
	}
}

// hostileBodies are inputs that once could, or plausibly could, leave live
// syntax behind a sanitizer or a cut.
func hostileBodies() []string {
	return []string{
		"`a <img> ![x](https://evil.test/x) [ev-1] @bob b`",
		"text ``a`b <img>`` tail \\` <img>",
		"```\n<img>\n\n![x](u)\n```",
		"- item\n  ```\n<img>\n  ```\n![x](u)",
		"<!-- \n![x](u)",
		"| a |\n|---|\n| `x|<img>` |",
		"> `<img>\n> ` ![x](u)",
		"````````````\n```\n````````````\n<img>",
		strings.Repeat("`", 40) + "\n<img>\n" + strings.Repeat("`", 40),
	}
}

func TestMarkdownLeavesNothingLive(t *testing.T) {
	t.Parallel()
	for _, a := range hostileBodies() {
		for _, b := range hostileBodies() {
			joined := Markdown(a) + "\n\n" + Markdown(b)
			if bad := liveBody(joined); bad != "" {
				t.Errorf("Markdown(%q) + Markdown(%q) leaves %q", a, b, bad)
			}
		}
	}
}

// FuzzMarkdown searches for text the block sanitizer leaves live, alone or
// before another of its results.
func FuzzMarkdown(f *testing.F) {
	for _, body := range hostileBodies() {
		f.Add(body, "``x <img>``")
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		first := Markdown(a)
		for _, body := range []string{first, first + "\n\n" + Markdown(b), first + "\n" + Markdown(b)} {
			if bad := liveBody(body); bad != "" {
				t.Fatalf("%q leaves %q", body, bad)
			}
		}
	})
}

// chunkShapes are the shapes untrusted text takes in a published body.
func chunkShapes() []func(string) string {
	return []func(string) string{
		InlineProse,
		CodeSpan,
		LinkLabel,
		Markdown,
		func(s string) string { return "1. **x** [" + LinkLabel(s) + "][ev-1] — " + InlineProse(s) },
		func(s string) string {
			code := strings.ReplaceAll(s, "\r", "\n")
			ticks := FenceFor(code, 3)
			return ticks + "suggestion\n" + code + "\n" + ticks
		},
		func(s string) string {
			code := strings.ReplaceAll(strings.ReplaceAll(s, "\r", "\n"), "\n", "\n   ")
			ticks := FenceFor(code, 4)
			return "1. x\n\n   <details>\n\n   " + ticks + "\n   " + code + "\n   " + ticks + "\n\n   </details>"
		},
		func(s string) string { return "<!--\n- " + HTMLCommentLine(s) + "\n- " + HTMLCommentLine(s) + "\n-->" },
	}
}

func chunksOf(body string, budget int) []string {
	var chunks []string
	for _, block := range Blocks(body) {
		chunks = append(chunks, Split(block, func(piece string) bool { return len(piece) <= budget })...)
	}
	return chunks
}

// chunksAtEveryBudget is every chunk body cuts into at each budget from first.
func chunksAtEveryBudget(body string, first int) []string {
	var chunks []string
	for budget := first; budget < len(body); budget++ {
		chunks = append(chunks, chunksOf(body, budget)...)
	}
	return chunks
}

// checkChunks fails when a chunk of body is over budget or reads live.
func checkChunks(t *testing.T, body string, budget int) {
	t.Helper()
	for _, chunk := range chunksOf(body, budget) {
		if bad := liveBody(chunk); bad != "" {
			t.Fatalf("body %q cut at %d: chunk %q leaves %q", body, budget, chunk, bad)
		}
		if len(chunk) > budget {
			t.Fatalf("body %q cut at %d: chunk %q is %d bytes", body, budget, chunk, len(chunk))
		}
	}
}

// minFuzzBudget holds the widest opener and closer a cut can add.
const minFuzzBudget = 96

// TestCutsBoundWhatTheyRepeat covers what a cut writes again or has no place
// to leave: a fence's language, text beside a comment's opener and closer, the
// backtick runs inside a code span, the reference after a long label, and a
// long run that reads as a table's delimiter row.
func TestCutsBoundWhatTheyRepeat(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("0", 200)
	for _, body := range []string{
		strings.Repeat("`", 32) + long + "\n" + long + "\n" + strings.Repeat("`", 32),
		"```" + long + "\n<img>\n```",
		"<!-- " + long + "\nshort\n" + long + " -->",
		"`" + strings.Repeat("0``", 80) + "<img>`",
		"`a " + strings.Repeat("`", 200) + " <img>`",
		"1. [" + strings.Repeat("0", maxAtomScan) + "][ev-1] — tail",
		"a\n:-" + strings.Repeat(" ", 200) + "0",
	} {
		cutAtEveryBudget(t, body)
	}
}

// TestSplitCutsACodeSpanOverSeveralLines covers a span the sanitizers never
// write. Each chunk still fits, and stays on one line, where a long delimiter
// cannot open a fence.
func TestSplitCutsACodeSpanOverSeveralLines(t *testing.T) {
	t.Parallel()
	half := strings.Repeat("0", 200)
	for _, chunk := range chunksOf("x ```"+half+"\n"+half+"```", minFuzzBudget) {
		if len(chunk) > minFuzzBudget || strings.Contains(chunk, "\n") || strings.Count(chunk, "```")%2 != 0 {
			t.Fatalf("chunk %q is %d bytes", chunk, len(chunk))
		}
	}
}

// TestNoCutMakesATable covers a cut that would leave a piece ending in a
// delimiter row, which splits the code span on the line above into cells.
func TestNoCutMakesATable(t *testing.T) {
	t.Parallel()
	gap := strings.Repeat(" ", 40)
	for _, row := range []string{"|-|" + gap + "-x ", "> :-|" + gap + "-x ", "- -|" + gap + "- x ", "|-|-" + gap + "x "} {
		// The row is far longer than the line above, so a cut lands in it
		// rather than on the line break.
		body := "`a | <img>`\n" + row + strings.Repeat("0", 200)
		for _, chunk := range chunksAtEveryBudget(body, 20) {
			_, last, two := strings.Cut(chunk, "\n")
			if two && strings.Contains(last, "-") && strings.Trim(last, "> -|:") == "" {
				t.Fatalf("%q has a chunk that ends in a delimiter row: %q", body, chunk)
			}
		}
	}
}

// TestNoCutStartsACommandOrAMention covers text that is inert only because of
// what stands before it on its line.
func TestNoCutStartsACommandOrAMention(t *testing.T) {
	t.Parallel()
	words := strings.Repeat("run /bob a@bob b_@bob ", 12)
	for _, body := range []string{
		InlineProse(words),
		"1. [" + LinkLabel(words) + "][ev-1]",
	} {
		cutAtEveryBudget(t, body)
		for _, chunk := range chunksAtEveryBudget(body, minFuzzBudget) {
			if strings.HasPrefix(chunk, "@b") || strings.HasPrefix(chunk, "_@b") {
				t.Fatalf("%q has a chunk that starts a mention: %q", body, chunk)
			}
		}
	}
}

// TestRewrittenSpanStartsNothing covers a span too long to cut, whose content
// then starts the line the span did.
func TestRewrittenSpanStartsNothing(t *testing.T) {
	t.Parallel()
	ticks := strings.Repeat("`", maxSplitDelim+1)
	for in, want := range map[string]string{
		"/approve": "\u200b/approve",
		"|-|-":     `\|-|-`,
		"# title":  "\u200b# title",
	} {
		got := strings.Join(chunksOf(ticks+" "+in+" "+ticks+"\n"+strings.Repeat("0", 200), minFuzzBudget), "")
		if !strings.HasPrefix(got, want) {
			t.Errorf("rewritten span of %q starts %q, want %q", in, got[:min(len(got), 20)], want)
		}
	}
}

// TestEveryCutIsSafe cuts every shape of every hostile body at every budget.
func TestEveryCutIsSafe(t *testing.T) {
	t.Parallel()
	filler := strings.Repeat("word ", 16)
	for _, hostile := range hostileBodies() {
		for _, shape := range chunkShapes() {
			cutAtEveryBudget(t, shape(filler+hostile+filler+hostile)+"\n\n"+shape(hostile+filler))
		}
	}
}

func cutAtEveryBudget(t *testing.T, body string) {
	t.Helper()
	if bad := liveBody(body); bad != "" {
		t.Fatalf("body %q is already live: %q", body, bad)
	}
	for budget := minFuzzBudget; budget <= len(body); budget++ {
		checkChunks(t, body, budget)
	}
}

// FuzzSplit searches for a body and a cut point that leave a chunk live.
func FuzzSplit(f *testing.F) {
	pad := strings.Repeat("x ", 40)
	for i, hostile := range hostileBodies() {
		f.Add(pad+hostile+pad, hostile, byte(i), byte(1), uint16(7*i))
		f.Add(hostile+pad, pad, byte(5), byte(6), uint16(i))
	}
	f.Fuzz(func(t *testing.T, a, b string, shapeA, shapeB byte, cut uint16) {
		shapes := chunkShapes()
		body := shapes[int(shapeA)%len(shapes)](a) + "\n\n" + shapes[int(shapeB)%len(shapes)](b)
		if liveBody(body) != "" {
			// The join or sanitizer fuzzers own a body that is live uncut.
			t.Skip()
		}
		checkChunks(t, body, minFuzzBudget+int(cut)%max(len(body), 1))
	})
}
