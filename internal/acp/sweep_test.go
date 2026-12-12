package acp

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/mdoracle"
)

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
