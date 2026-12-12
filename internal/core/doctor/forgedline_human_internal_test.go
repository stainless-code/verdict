package doctorcore

import (
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/forgedline"
)

func TestCheckDetailCannotForgeLines(t *testing.T) {
	t.Parallel()
	rec := &forgedline.Recorder{}
	st := &state{req: &Request{Runtime: &core.Runtime{Progress: rec}}}
	st.add("gh auth", severityWarn, false, forgedline.Value)
	forgedline.AssertNoForgedLine(t, rec.String(), "WARN gh auth — "+forgedline.Named)
}
