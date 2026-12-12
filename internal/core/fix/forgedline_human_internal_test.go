package fixcore

import (
	"bytes"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/forgedline"
)

func TestPassBlockCannotForgeLines(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	st := &state{req: &Request{Human: &out}}
	st.printPassBlock(&passBlock{
		full: "abcdef0123456789", locator: forgedline.Value, severity: "important",
		body:    "first line\n" + forgedline.Value,
		anchors: &Anchors{Path: forgedline.Value},
		brief:   &core.Brief{Outcome: forgedline.Value, Approach: forgedline.Value, Questions: []string{forgedline.Value}},
	}, 1, "ledger.json")
	forgedline.AssertNoForgedLine(t, out.String(), "finding:\n  | first line\n  | x\n  | error: forged\n")
	forgedline.AssertNoForgedLine(t, out.String(), "  approach: "+forgedline.Named)
}
