package forgejo

import (
	"strings"
	"testing"
)

// TestWalkReviewsReadsTheLastHeaderBlock: a proxy answers before the host
// does, and only the host's header says where the list ends.
func TestWalkReviewsReadsTheLastHeaderBlock(t *testing.T) {
	t.Parallel()
	for name, head := range map[string]string{
		"proxy first":  "HTTP/1.1 200 Connection established\r\n\r\nHTTP/2 200 \r\nX-Total-Count: 1\r\n\r\n",
		"bare newline": "HTTP/1.1 200 OK\nx-total-count: 1\n\n",
	} {
		pages, uncountable, err := WalkReviews(func(int) (string, error) { return head + `[{"id":1}]`, nil })
		if err != nil || uncountable || strings.Join(pages, "") != `[{"id":1}]` {
			t.Errorf("%s: pages = %q, uncountable %v, %v", name, pages, uncountable, err)
		}
	}
}
