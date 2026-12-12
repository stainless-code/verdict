package handoff

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/mdoracle"
)

func TestStoredTextStaysInertInTheHandoff(t *testing.T) {
	t.Parallel()
	for _, value := range mdoracle.Poisons() {
		for _, floor := range []string{value, FloorOff} {
			data := &Data{}
			mdoracle.Fill(data, value)
			data.Floor, data.Caution = floor, "caution"
			out := strings.Join(render(data), newline)
			mdoracle.Check(t, "handoff", value, out)
			mdoracle.Reached(t, "handoff", out)
		}
	}
}
