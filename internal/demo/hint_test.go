package demo

import (
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testkit"
)

// TestDemoRendersEveryHintInItsOwnFlags holds each refusal demo can render
// against demo's surface: --agent, --keep, and --timeout are its flags, it
// takes no agent arguments, and a bundle file is gone once it refuses.
func TestDemoRendersEveryHintInItsOwnFlags(t *testing.T) {
	t.Parallel()
	rerun := []string{"--agent", "--keep"}
	for code, names := range map[string][]string{
		"agent-mismatch":             {"--agent"},
		"agent-timeout":              {"--timeout"},
		"bad-panel":                  rerun,
		"bad-review-input":           rerun,
		"bad-review-schema":          rerun,
		"bad-validation":             rerun,
		"controls-unavailable":       nil,
		"coverage-incomplete":        rerun,
		"diff-too-large":             nil,
		"missing-chunk-coverage":     rerun,
		"missing-chunk-snapshot":     rerun,
		"panel-stale":                rerun,
		"repair-exhausted":           rerun,
		"review-insufficient":        rerun,
		"review-sandbox-unavailable": {"--agent"},
		"stale-review-artifact":      rerun,
		"upstream-diff-too-large":    nil,
		"validation-stale":           rerun,
	} {
		t.Run(code, func(t *testing.T) {
			t.Parallel()
			r, _, diag := newRunner(t, false)
			refuse(r, &core.RefusalError{Code: code, Message: "refused", Problems: []core.Problem{{Path: "$"}}})
			if printed := diag.String(); !strings.Contains(printed, "\ntry: ") ||
				!slices.Equal(testkit.HintNames(printed), names) {
				t.Errorf("try: line names %q, want %q\n%s", testkit.HintNames(printed), names, printed)
			}
		})
	}
}
