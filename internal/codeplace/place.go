// Package codeplace says which lines of a file a finding is about, and finds
// them again in a later version of the file.
//
// It answers only when it is sure. Lines that occur once are found wherever
// they are. Lines that occur more than once are told apart by the code around
// them, and when that fits several, or none, the answer is no: a decision about
// these lines must not cover others that merely look the same.
package codeplace

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
)

// around is how many lines with text on each side tell a place from another.
const around = 3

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
type Place struct {
	// File is the version of the file that Line counts in.
	File string `json:"file"`
	// Lines and Around are digests of the lines and of the code around them.
	Lines  string `json:"lines"`
	Around string `json:"around"`
	// Line is the last of Span lines.
	Line int `json:"line" min:"1"`
	Span int `json:"span" min:"1"`
	// Alone says that no other lines in the file read the same.
	Alone bool `json:"alone"`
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
	return Place{
		File: text.Version, Lines: lines, Around: surroundings(text, last, span), Line: last, Span: span,
		Alone: text.Whole && len(find(text, lines, span)) == 1,
	}, true
}

// Find is the same place in text, and false when the lines are not there any
// more or cannot be told from others.
func (p *Place) Find(text *Text) (Place, bool) {
	if p.File != "" && p.File == text.Version {
		return *p, true
	}
	found := find(text, p.Lines, p.Span)
	if len(found) != 1 || !p.Alone || !text.Whole {
		found = slices.DeleteFunc(found, func(last int) bool { return surroundings(text, last, p.Span) != p.Around })
	}
	if len(found) != 1 {
		return Place{}, false
	}
	return At(text, found[0]-p.Span+1, found[0])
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

func surroundings(text *Text, last, span int) string {
	return digest(slices.Concat(near(text, last-span, -1), []string{""}, near(text, last+1, 1)))
}

// near is the first few lines with text, walking from line n in one direction.
func near(text *Text, n, step int) []string {
	var out []string
	for ; len(out) < around; n += step {
		line, ok := text.Lines[n]
		if !ok {
			break
		}
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

func digest(lines []string) string {
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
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
