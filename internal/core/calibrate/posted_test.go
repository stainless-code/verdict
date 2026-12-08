package calibratecore

import (
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

// TestPostedBodyIsTheSanitizedComment pins the bytes the join looks for on the
// literal post writes.
func TestPostedBodyIsTheSanitizedComment(t *testing.T) {
	t.Parallel()
	entry := jq.NewObj("body", "See <b> and `<i>`.", "suggestion", "x := `<y>`")
	want := "See &lt;b> and `<i>`.\n\n```suggestion\nx := `<y>`\n```"
	for _, provider := range []string{"github", "gitlab"} {
		host, ok := liveHostFor(provider)
		if !ok {
			t.Fatalf("no %s live host", provider)
		}
		if got := host.posted(entry); got != want {
			t.Errorf("%s posted body = %q, want %q", provider, got, want)
		}
	}
}
