package config

import (
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/hunks"
)

// ExcludedNames reports whether a privacy exclusion glob covers any name of one
// diff section: the b-side path, the a-side path when the section renamed it,
// and each name it may have when it does not settle that. One match withholds
// the whole section, so a rename out of an excluded path never discloses the
// other endpoint's bytes.
func ExcludedNames(names, exclusions []string) bool {
	return slices.ContainsFunc(exclusions, func(glob string) bool {
		return slices.ContainsFunc(names, func(name string) bool { return Match(glob, name) })
	})
}

// WithoutExcludedSections returns diffText without the file sections the
// personal privacy exclusions cover, so a model-facing export can publish a
// diff that still holds every kept section byte for byte. The bytes before the
// first header are kept; with no exclusions the input comes back unchanged.
func WithoutExcludedSections(diffText string, exclusions []string) string {
	if len(exclusions) == 0 || diffText == "" {
		return diffText
	}
	preamble, sections := hunks.Sections(diffText)
	kept := make([]string, 0, len(sections))
	for i := range sections {
		names := hunks.SectionNames(sections[i])
		if ExcludedNames(names.All(), exclusions) {
			continue
		}
		kept = append(kept, sections[i])
	}
	return preamble + strings.Join(kept, "")
}
