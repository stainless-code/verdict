package lsp

import (
	"testing"

	"github.com/stainless-code/verdict/internal/core/query"
	"github.com/stainless-code/verdict/internal/testkit/mdoracle"
)

// TestStoredTextStaysInertInHover puts live Markdown into every stored string a
// hover reads.
func TestStoredTextStaysInertInHover(t *testing.T) {
	t.Parallel()
	for _, value := range mdoracle.Poisons() {
		for _, checked := range []string{"passed", value} {
			shown := &shownFinding{finding: &query.Finding{
				Record: mdoracle.Record(t, value),
				Check:  &query.FindingCheck{Command: value, Status: checked, Named: true},
				Rules:  []query.RuleRef{{ID: value}, {ID: value, Path: value, Line: 3}},
			}}
			mdoracle.Fill(&shown.diag, value)
			out := hoverView{}.section(shown)
			mdoracle.Check(t, "hover", value, out)
			mdoracle.Reached(t, "hover", out)
		}
	}
}
