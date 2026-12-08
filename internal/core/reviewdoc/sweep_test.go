package reviewdoc_test

import (
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/reviewdoc"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/testkit/mdoracle"
)

// TestStoredTextStaysInertInTheReviewBody puts live Markdown into every stored
// string the review body and the fix prompt read.
func TestStoredTextStaysInertInTheReviewBody(t *testing.T) {
	t.Parallel()
	for _, value := range mdoracle.Poisons() {
		var outputs []string
		for _, in := range sweepInputs(t, value) {
			out := reviewdoc.Render(in)
			mdoracle.Check(t, "review body", value, out)
			outputs = append(outputs, out)
		}
		mdoracle.Reached(t, "review body", outputs...)

		prompt := reviewdoc.RenderFixPrompt(mdoracle.Record(t, value, "verification", nil))
		mdoracle.Check(t, "fix prompt", value, prompt)
		mdoracle.Reached(t, "fix prompt", prompt)
	}
}

// sweepInputs covers the withheld, insufficient, and clean shapes, linked and
// unlinked.
func sweepInputs(t *testing.T, value string) []*reviewdoc.RenderInput {
	t.Helper()
	var inputs []*reviewdoc.RenderInput
	for _, baseURL := range []string{"", "https://host.test/o/r/blob"} {
		for _, shape := range []string{"withheld", "insufficient", "no-receipt", "clean"} {
			in := sweepInput(t, value)
			in.BaseURL = baseURL
			reshape(in, shape, value)
			inputs = append(inputs, in)
		}
	}
	return inputs
}

// sweepInput is a withheld review with value in every stored string.
func sweepInput(t *testing.T, value string) *reviewdoc.RenderInput {
	t.Helper()
	in := &reviewdoc.RenderInput{}
	mdoracle.Fill(in, value)
	// These are Markdown their own renderers already settled.
	in.Banners, in.Basis, in.Topology, in.Diagram = nil, "", "", ""
	in.HeadFull, in.Security = testHeadFull, ""
	in.Review = jq.NewObj("summary", value, "security_summary", value, "head", value, "base", value,
		"model", value, "lenses", []any{value}, "effort", value)
	in.Entries = []any{mdoracle.Record(t, value)}
	in.Kept = []any{mdoracle.Record(t, value), mdoracle.Record(t, value, "kind", "section", "path", nil)}
	in.Moved = []any{mdoracle.Record(t, value, "anchored", false)}
	in.FixPrompt = true
	in.Verification.Confirmed, in.Verification.Contested = 1, 1
	in.Verification.Finders.Completed, in.Verification.Finders.Pending = 2, 1
	in.SpecChecks = nil
	for _, status := range []string{"met", "violated", "unmet", "n/a"} {
		in.SpecChecks = append(in.SpecChecks, core.SpecCheck{
			Item: value, Status: status, Note: value, FindingSig: value,
			Evidence: core.SpecEvidence{Path: value, Quote: value, Line: 3},
		})
	}
	return in
}

func reshape(in *reviewdoc.RenderInput, shape, value string) {
	switch shape {
	case "insufficient":
		in.Approval.Insufficient = true
	case "no-receipt":
		in.Approval.Insufficient, in.Evidence = true, nil
	case "clean":
		in.Approval.Approved = true
		in.Kept, in.Moved = nil, nil
		in.BundleMeta.Files = append(in.BundleMeta.Files, reviewdoc.MetaFile{Path: value, HasStats: true})
	}
}
