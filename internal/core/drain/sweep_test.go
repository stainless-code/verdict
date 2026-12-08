package drain

import (
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/mdoracle"
)

// TestStoredTextStaysInertInDrainReplies puts live Markdown into every draft
// body a drain posts.
func TestStoredTextStaysInertInDrainReplies(t *testing.T) {
	t.Parallel()
	for _, value := range mdoracle.Poisons() {
		req, _, _ := postFixture(t, map[string]string{"PRRT_1": value, "PRRT_2": value, "PRRT_3": value})
		req.DryRun = true
		res, ref := Post(req)
		if ref != nil {
			t.Fatal(ref)
		}
		if len(res.Planned) != 3 {
			t.Fatalf("planned %d replies, want 3", len(res.Planned))
		}
		for _, planned := range res.Planned {
			mdoracle.Check(t, "drain reply", value, planned.Body)
			mdoracle.Reached(t, "drain reply", planned.Body)
		}
	}
}
