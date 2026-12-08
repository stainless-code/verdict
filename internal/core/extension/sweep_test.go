package extensioncore_test

import (
	"testing"

	extensioncore "github.com/stainless-code/verdict/internal/core/extension"
	"github.com/stainless-code/verdict/internal/testkit/mdoracle"
)

// TestProgramTextStaysInertInTheEvidence puts live Markdown into every string
// of an extension run.
func TestProgramTextStaysInertInTheEvidence(t *testing.T) {
	t.Parallel()
	for _, value := range mdoracle.Poisons() {
		evidence := &extensioncore.Evidence{}
		mdoracle.Fill(evidence, value)
		out := evidence.Markdown()
		mdoracle.Check(t, "extension evidence", value, out)
		mdoracle.Reached(t, "extension evidence", out)
	}
}
