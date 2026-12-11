package loop

import (
	"bytes"
	"strings"
	"testing"

	loopcore "github.com/stainless-code/verdict/internal/core/loop"
	"github.com/stainless-code/verdict/internal/forgedline"
)

func TestRefusalRenderCannotForgeLines(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	render(&out, &loopcore.Data{
		Stop:    loopcore.StopRefused,
		Refusal: &loopcore.Refusal{Code: "agent-failed", Message: forgedline.Value},
	})
	got := out.String()
	if !strings.Contains(got, "loop: agent-failed: "+forgedline.Named+"\n") {
		t.Errorf("render lacks the folded refusal line:\n%s", got)
	}
	for line := range strings.SplitSeq(got, "\n") {
		if strings.HasPrefix(line, "error:") {
			t.Errorf("forged line %q in render:\n%s", line, got)
		}
	}
}

func TestRoundRenderCannotForgeLines(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	render(&out, &loopcore.Data{Stop: loopcore.StopRefused, Rounds: []loopcore.Round{{Round: 1, Bundle: forgedline.Value}}})
	forgedline.AssertNoForgedLine(t, out.String(), "loop: round 1  "+forgedline.Named)
}

func TestRefusalRenderNamesTheCodeOnce(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	render(&out, &loopcore.Data{Stop: loopcore.StopRefused, Refusal: &loopcore.Refusal{
		Code: "coverage-incomplete", Message: "coverage-incomplete: no coverage[] attestation in review.json",
	}})
	if want := "loop: coverage-incomplete: no coverage[] attestation in review.json\n"; !strings.Contains(out.String(), want) {
		t.Errorf("render = %q, want the line %q", out.String(), want)
	}
}
