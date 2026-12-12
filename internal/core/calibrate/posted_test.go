package calibratecore

import (
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

func TestPostedBodyIsTheSanitizedComment(t *testing.T) {
	t.Parallel()
	entry := jq.NewObj("body", "See <b> and `<i>`.", "suggestion", "x := `<y>`")
	want := "See &lt;b> and `<i>`.\n\n```suggestion\nx := `<y>`\n```"
	if got := postedBody(entry); got != want {
		t.Errorf("posted body = %q, want %q", got, want)
	}
}
