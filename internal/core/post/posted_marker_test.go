package postcore

import (
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

// TestPostedCommentCarriesSourcesThenMarker pins the bytes calibrate's tests
// and evals feed back to the join, so the writer cannot drift from them.
func TestPostedCommentCarriesSourcesThenMarker(t *testing.T) {
	t.Parallel()
	finding := jq.NewObj("path", "notes.txt", "line", 2, "body", "Claim with enough substance.",
		"sources", []any{"kb/rule.md"})
	body, _ := projectComment(finding, "c111111111111111111111111111111111111111").Get("body")
	want := "Claim with enough substance.\n\nSources used: kb/rule.md\n\n" +
		"<!-- verdict-finding sig=c111111111111111111111111111111111111111 -->"
	if body != want {
		t.Errorf("posted body = %q, want %q", body, want)
	}
}
