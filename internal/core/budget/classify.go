// Package budget classifies one captured diff into a review depth before any
// agent launches.
package budget

import (
	"fmt"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
)

// The three tiers the operator sees.
const (
	TierLight    = "light"
	TierStandard = "standard"
	TierDeep     = "deep"
)

// The cross-check modes a tier buys.
const (
	// CrossOff launches no cross-check.
	CrossOff = "off"
	// CrossOpposite launches one directed check per origin, checked by the
	// opposite finder.
	CrossOpposite = "opposite-finder"
)

// RequestAuto asks the classifier to decide; the three tier names ask for a
// depth outright and consult no rule.
const RequestAuto = "auto"

const (
	lightMaxFiles = 3
	lightMaxBytes = 4096
)

var cheapRoles = []string{"docs", "test", "generated"}

// The closed reason vocabulary recorded in provenance and --json.
const (
	// ReasonDocsOnly says every changed row is documentation, a test, or
	// generated output.
	ReasonDocsOnly = "docs-or-test-only"
	// ReasonStandardSize says nothing special held: no sensitive path, no
	// docs-only tree, under the threshold, and not tiny.
	ReasonStandardSize = "standard-size"
)

// File is one changed row: the repository-relative path, the path it was
// renamed from when the bundle recorded one, and the role the bundle resolved
// for it (docs, test, generated, config, or source).
type File struct {
	Path         string
	PreviousPath string
	Role         string
}

// Inputs is everything the classifier may read: the bundle's measurements, the
// resolved walkthrough thresholds, and the built-in globs extended by the
// repository's configuration.
type Inputs struct {
	Files     []File
	Sensitive []string
	FileCount int
	DiffBytes int
	MaxFiles  int
	MaxBytes  int
}

// Decision is the resolved tier, the signals that produced it, and the finder
// count the tier buys.
type Decision struct {
	Tier    string
	Reasons []string
	Finders int
}

// ValidRequest reports whether raw is auto or one of the three tier names. Both
// the flag and the configuration key accept exactly this vocabulary.
func ValidRequest(raw string) bool {
	switch raw {
	case RequestAuto, TierLight, TierStandard, TierDeep:
		return true
	default:
		return false
	}
}

// Dispatch returns the honest launch shape one tier buys: light runs one
// finder with no cross-check, while standard and deep run two finders with the
// opposite-finder cross-check.
func Dispatch(tier string) (finders int, cross string) {
	finders = 2
	if tier == TierLight {
		finders = 1
	}
	return finders, CrossForCount(finders)
}

// CrossForCount names the cross-check mode one effective finder count buys:
// a single finder cannot cross-check itself, and two finders always do.
func CrossForCount(finders int) string {
	if finders == 1 {
		return CrossOff
	}
	return CrossOpposite
}

// ForTier builds the decision an explicitly requested tier produces: the
// dispatch that tier buys and no rule reasons, because no rule decided it.
func ForTier(tier string) Decision {
	finders, _ := Dispatch(tier)
	return Decision{Tier: tier, Reasons: []string{}, Finders: finders}
}

// Classify applies the six ordered rules and returns the first match. Rules:
//
//	R1  a changed path matches a sensitive glob      -> deep
//	R2  docs/test/generated only, under threshold    -> light
//	R3  docs/test/generated only, over threshold     -> standard
//	R4  over the walkthrough threshold               -> deep
//	R5  a tiny diff with readable rows                -> light
//	R6  otherwise                                     -> standard
func Classify(in *Inputs) Decision {
	if glob, ok := sensitiveHit(in); ok {
		return decision(TierDeep, SensitiveLine(glob))
	}
	docsOnly := len(in.Files) > 0 && cheapTree(in.Files)
	over := overThreshold(in)
	switch {
	case docsOnly && !over:
		return decision(TierLight, ReasonDocsOnly)
	case docsOnly:
		return decision(TierStandard, ReasonDocsOnly, thresholdReason("large-docs-only", in))
	case over:
		return decision(TierDeep, thresholdReason("walkthrough-threshold", in))
	case len(in.Files) > 0 && in.DiffBytes > 0 && in.FileCount <= lightMaxFiles && in.DiffBytes <= lightMaxBytes:
		return decision(TierLight, fmt.Sprintf("tiny-diff: %d/%d", in.FileCount, in.DiffBytes))
	default:
		return decision(TierStandard, ReasonStandardSize)
	}
}

func decision(tier string, reasons ...string) Decision {
	finders, _ := Dispatch(tier)
	return Decision{Tier: tier, Reasons: reasons, Finders: finders}
}

func overThreshold(in *Inputs) bool {
	return in.FileCount > in.MaxFiles || in.DiffBytes > in.MaxBytes
}

func thresholdReason(prefix string, in *Inputs) string {
	return fmt.Sprintf("%s: %d/%d", prefix, in.MaxFiles, in.MaxBytes)
}

func cheapTree(files []File) bool {
	for i := range files {
		if !slices.Contains(cheapRoles, files[i].Role) {
			return false
		}
	}
	return true
}

func sensitiveHit(in *Inputs) (string, bool) {
	paths := sensitivePaths(in.Files)
	for _, path := range paths {
		for _, glob := range in.Sensitive {
			if config.Match(glob, path) {
				return glob, true
			}
		}
	}
	return "", false
}

func sensitivePaths(files []File) []string {
	paths := make([]string, 0, len(files))
	for i := range files {
		paths = append(paths, files[i].Path)
		if files[i].PreviousPath != "" {
			paths = append(paths, files[i].PreviousPath)
		}
	}
	slices.Sort(paths)
	return paths
}

// SensitiveLine renders the reason one glob produced, so the recorded string
// and the classifier's own vocabulary cannot drift.
func SensitiveLine(glob string) string { return "sensitive-path: " + glob }

// Vocabulary renders every accepted request value in documentation order, so a
// refusal message and the usage line cannot drift from what ValidRequest takes.
func Vocabulary() string {
	return strings.Join([]string{RequestAuto, TierLight, TierStandard, TierDeep}, "|")
}
