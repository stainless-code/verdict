package testkit

import (
	"regexp"
	"slices"
	"strings"
)

// hintName matches what a hint asks an operator to type or open: a long flag,
// the bare pass-through separator, or a JSON artifact.
var hintName = regexp.MustCompile(`'--'|--[a-z][a-z-]*|[a-z]+(?:\.[a-z]+)*\.json`)

// HintNames returns the flags and files the `try:` lines of rendered refusal
// text name, sorted and deduplicated, so a verb's test can hold them against
// the surface that verb really has.
func HintNames(rendered string) []string {
	var names []string
	for line := range strings.SplitSeq(rendered, "\n") {
		if strings.HasPrefix(line, "try: ") {
			for _, name := range hintName.FindAllString(line, -1) {
				names = append(names, strings.Trim(name, "'"))
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}
