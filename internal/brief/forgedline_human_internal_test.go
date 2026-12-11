package brief

import (
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/forgedline"
)

func TestRenderCannotForgeLines(t *testing.T) {
	t.Parallel()
	out := Render(&core.Brief{
		Outcome: forgedline.Value, Approach: forgedline.Value,
		Sites:     []core.BriefSite{{Path: forgedline.Value}},
		Questions: []string{forgedline.Value},
	})
	forgedline.AssertNoForgedLine(t, out, "  outcome: "+forgedline.Named+"\n")
}
