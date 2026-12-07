package drain

import (
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testkit"
)

// TestDrainRendersEveryHintInItsOwnFlags holds each refusal whose shared hint
// drain cannot follow against drain's surface: it reads no personal agents,
// offers no sandbox opt-out, drafts drain.replies.json, and posts it itself.
func TestDrainRendersEveryHintInItsOwnFlags(t *testing.T) {
	t.Parallel()
	for code, names := range map[string][]string{
		"agent-mismatch":             {"--agent"},
		"post-secret-shaped":         {"--post", "drain.replies.json"},
		"review-sandbox-unavailable": {"--agent"},
		"stale-review-artifact":      {"drain.replies.json"},
	} {
		t.Run(code, func(t *testing.T) {
			t.Parallel()
			diag := &strings.Builder{}
			r := &cli.Runner{Cmd: verbDrain, Diag: diag, Effective: cli.Defaults()}
			r.Refuse(&core.RefusalError{Code: code, Message: "refused"})
			if printed := diag.String(); !strings.Contains(printed, "\ntry: ") ||
				!slices.Equal(testkit.HintNames(printed), names) {
				t.Errorf("try: line names %q, want %q\n%s", testkit.HintNames(printed), names, printed)
			}
		})
	}
}
