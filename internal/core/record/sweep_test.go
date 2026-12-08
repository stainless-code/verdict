package recordcore_test

import (
	"testing"

	"github.com/stainless-code/verdict/internal/core/coverage"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/testkit/mdoracle"
)

// TestStoredTextStaysInertInTheCoverageLine puts live Markdown into the file
// names and ranges the coverage line lists.
func TestStoredTextStaysInertInTheCoverageLine(t *testing.T) {
	t.Parallel()
	for _, value := range mdoracle.Poisons() {
		percent := 50
		out := recordcore.AppendCoverageLine("body", &coverage.Summary{
			Percent: &percent, Present: true, Total: 2, Attested: 1,
			Unattested: []coverage.Gap{{File: value, Ranges: value}},
		})
		mdoracle.Check(t, "coverage line", value, out)
		mdoracle.Reached(t, "coverage line", out)
	}
}
