package acp

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/mdoracle"
)

// TestStoredTextStaysInertInAnswers puts live Markdown into every stored
// string a chat answer reads, and checks that no answer leaves it live.
func TestStoredTextStaysInertInAnswers(t *testing.T) {
	t.Parallel()
	for _, value := range mdoracle.Poisons() {
		var ans answer
		mdoracle.Fill(&ans, value)
		for _, name := range []string{cmdBundles, cmdFindings, cmdFinding, cmdCopy} {
			out := strings.Join(ans.render(name), "")
			mdoracle.Check(t, name, value, out)
			mdoracle.Reached(t, name, out)
		}
		refused := strings.Join(refusedChunks(value, value, value), "")
		mdoracle.Check(t, "refusal", value, refused)
		mdoracle.Reached(t, "refusal", refused)
	}
}
