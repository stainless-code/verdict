package lsp

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core/query"
	"github.com/stainless-code/verdict/internal/jq"
)

// TestHoverQuoteStatusIsNeverMarkdown proves a stored quote status renders
// as one of the schema's words or as a code span: a crafted store cannot put
// a link, an image, an autolink, or HTML into the hover through it.
func TestHoverQuoteStatusIsNeverMarkdown(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ status, want string }{
		{"verified", "Evidence (quote verified):"},
		{"unverified", "Evidence (quote unverified):"},
		{"unchecked", "Evidence (quote unchecked):"},
		{"[x](http://evil)", "Evidence (quote `[x](http://evil)`):"},
		{"![p](http://evil/x.png)", "Evidence (quote `![p](http://evil/x.png)`):"},
		{"<img src=x onerror=1>", "Evidence (quote `<img src=x onerror=1>`):"},
		{"[click](command:evil)", "Evidence (quote `[click](command:evil)`):"},
		{"<http://evil>", "Evidence (quote `<http://evil>`):"},
		{"a`b](http://evil)", "Evidence (quote ``a`b](http://evil)``):"},
	} {
		rec := jq.NewObj("severity", "critical", "status", "open", "quote", "x := 1",
			"verification", jq.NewObj("quote", tc.status))
		got := hoverView{}.section(&shownFinding{finding: &query.Finding{Record: rec}})
		if !strings.Contains(got, "\n\n"+tc.want+"\n\n") {
			t.Errorf("status %q: hover =\n%s\nwant a line %q", tc.status, got, tc.want)
		}
	}
}
