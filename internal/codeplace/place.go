// Package codeplace says which lines of a file a finding is about, and finds
// them again in a later version of the file.
//
// It answers only when it is sure. Lines that occur once are found wherever
// they are. Lines that occur more than once are told apart by the code above or
// below them, as much of it as it takes, and when that fits several, or none,
// the answer is no: a decision about these lines must not cover others that
// merely look the same.
package codeplace

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
)

const (
	// around is how many lines with text on a side tell a place from another at
	// least, and reach how far to look when that is not enough.
	around, reach = 3, 200
	// edge stands for the start or the end of the file.
	edge = "\x00"
)

// Text is a version of a file.
type Text struct {
	// Lines are its lines by number, without their ends.
	Lines map[int]string
	// Version names it. The same version is the same text.
	Version string
	// Whole says that Lines holds every line, not only those a diff shows.
	Whole bool
}

// Place is where a finding is, and what is there.
type Place struct { //nolint:govet // field order is the published property order
	// File is the version of the file that Line counts in.
	File string `json:"file"`
	// Lines is a digest of the lines, and Above and Below are digests of the next
	// Up and Down lines with text around them. No other lines that read the same
	// have either of them, and one is "" when that is so for the first 200.
	Lines string `json:"lines"`
	Above string `json:"above"`
	Below string `json:"below"`
	Up    int    `json:"up"`
	Down  int    `json:"down"`
	// Before and After are digests of all that is above and below the lines, and
	// Rest is how many lines are below. They are "" where a diff is all there is.
	Before string `json:"before"`
	After  string `json:"after"`
	Rest   int    `json:"rest"`
	// Line is the last of Span lines.
	Line int `json:"line" min:"1"`
	Span int `json:"span" min:"1"`
	// Alone says that no other lines in the file read the same.
	Alone bool `json:"alone"`
	// Whole says that all of the file was known, not only what a diff shows.
	Whole bool `json:"whole"`
}

// At is the place of the lines from first to last, and false when text does not
// hold them all.
func At(text *Text, first, last int) (Place, bool) {
	span := last - first + 1
	if first < 1 || span < 1 {
		return Place{}, false
	}
	lines, ok := block(text, last, span)
	if !ok {
		return Place{}, false
	}
	place := Place{File: text.Version, Lines: lines, Line: last, Span: span, Whole: text.Whole}
	var others []int
	if text.Whole {
		others = slices.DeleteFunc(find(text, lines, span), func(n int) bool { return n == last })
		place.Alone = len(others) == 0
		place.Rest = len(text.Lines) - last
		place.Before, place.After = stretch(text, 1, last-span), stretch(text, last+1, len(text.Lines))
	}
	place.Above, place.Up = tellApart(text, last-span, -1, others, -span)
	place.Below, place.Down = tellApart(text, last+1, 1, others, 1)
	return place, true
}

// tellApart is the digest of as many lines from line n on as it takes until no
// other place has the same. The others are given by their last line, and shift
// leads from it to where the same walk begins there.
func tellApart(text *Text, n, step int, others []int, shift int) (digested string, count int) {
	need := around
	for _, other := range others {
		need = max(need, alike(text, n, other+shift, step)+1)
	}
	seen := near(text, n, step, need)
	if need > reach {
		return "", 0
	}
	return digest(seen), len(seen)
}

// alike is how many lines with text two walks have in common.
func alike(text *Text, a, b, step int) int {
	for n := range reach {
		lineA, nextA := text.next(a, step)
		lineB, nextB := text.next(b, step)
		if lineA != lineB {
			return n
		}
		a, b = nextA, nextB
	}
	return reach
}

// Find is the same place in text, and false when the lines are not there any
// more or cannot be told from others.
func (p *Place) Find(text *Text) (Place, bool) {
	if p.File != "" && p.File == text.Version {
		return *p, true
	}
	found := find(text, p.Lines, p.Span)
	if last := p.untouched(text, found); last > 0 {
		return At(text, last-p.Span+1, last)
	}
	if len(found) != 1 || !p.Alone || !text.Whole {
		found = p.among(text, found)
	}
	if len(found) != 1 {
		return Place{}, false
	}
	return At(text, found[0]-p.Span+1, found[0])
}

// untouched is the one of found that nothing above changed for, or nothing
// below, and 0 when both did.
func (p *Place) untouched(text *Text, found []int) int {
	if !p.Whole || !text.Whole {
		return 0
	}
	count := len(text.Lines)
	if slices.Contains(found, p.Line) && stretch(text, 1, p.Line-p.Span) == p.Before {
		return p.Line
	}
	if last := count - p.Rest; slices.Contains(found, last) && stretch(text, last+1, count) == p.After {
		return last
	}
	return 0
}

// stretch is a digest of the lines from first to last.
func stretch(text *Text, first, last int) string {
	var lines []string
	for n := first; n <= last; n++ {
		lines = append(lines, text.Lines[n])
	}
	return digest(lines)
}

// among picks the lines with the same code around them. One side is enough when
// the whole file is known, before and now.
func (p *Place) among(text *Text, found []int) []int {
	otherAbove := func(last int) bool {
		return p.Above == "" || digest(near(text, last-p.Span, -1, p.Up)) != p.Above
	}
	otherBelow := func(last int) bool {
		return p.Below == "" || digest(near(text, last+1, 1, p.Down)) != p.Below
	}
	above := slices.DeleteFunc(slices.Clone(found), otherAbove)
	if both := slices.DeleteFunc(slices.Clone(above), otherBelow); len(both) > 0 || !p.Whole || !text.Whole {
		return both
	}
	return append(above, slices.DeleteFunc(slices.Clone(found), otherBelow)...)
}

// find lists the last line of every block that reads as digest says.
func find(text *Text, digest string, span int) []int {
	var out []int
	for last := range text.Lines {
		if got, ok := block(text, last, span); ok && got == digest {
			out = append(out, last)
		}
	}
	return out
}

func block(text *Text, last, span int) (string, bool) {
	lines := make([]string, 0, span)
	for n := last - span + 1; n <= last; n++ {
		line, ok := text.Lines[n]
		if !ok {
			return "", false
		}
		lines = append(lines, line)
	}
	return digest(lines), true
}

// near is the first few lines with text, walking from line n in one direction.
// Where the file ends, the edge is one of them.
func near(text *Text, n, step, count int) []string {
	var out []string
	for len(out) < count {
		line, next := text.next(n, step)
		if line == "" {
			break
		}
		out = append(out, line)
		if line == edge {
			break
		}
		n = next
	}
	return out
}

// next is the first line with text from line n on, and where to go on. It is
// the edge at the end of the file, and "" where a diff shows no more.
func (t *Text) next(n, step int) (line string, after int) {
	for ; ; n += step {
		line, ok := t.Lines[n]
		switch {
		case !ok && t.Whole:
			return edge, n
		case !ok:
			return "", n
		case strings.TrimSpace(line) != "":
			return line, n + step
		}
	}
}

func digest(lines []string) string {
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:len(sum)/2])
}

// Quoted is the place of code that was quoted, and false when it occurs nowhere
// or more than once. Only a whole text can tell.
func Quoted(text *Text, quote string) (Place, bool) {
	want := strings.Split(strings.TrimSpace(quote), "\n")
	if !text.Whole || want[0] == "" {
		return Place{}, false
	}
	var found []int
	for last := range text.Lines {
		if reads(text, last-len(want)+1, want) {
			found = append(found, last)
		}
	}
	if len(found) != 1 {
		return Place{}, false
	}
	return At(text, found[0]-len(want)+1, found[0])
}

func reads(text *Text, first int, want []string) bool {
	for i, line := range want {
		if got, ok := text.Lines[first+i]; !ok || strings.TrimSpace(got) != strings.TrimSpace(line) {
			return false
		}
	}
	return true
}

// Split makes a whole text of a file's content. A line's end is no part of it,
// so a checkout with other line endings reads the same.
func Split(content, version string) *Text {
	text := &Text{Lines: map[int]string{}, Version: version, Whole: true}
	n := 0
	for line := range strings.Lines(content) {
		n++
		text.Lines[n] = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	}
	return text
}

// Shows reports whether text has every one of lines where they are.
func (t *Text) Shows(lines map[int]string) bool {
	for n, line := range lines {
		if got, ok := t.Lines[n]; !ok || got != line {
			return false
		}
	}
	return true
}
