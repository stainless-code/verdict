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

// TestWalkReviewsRefusesAProxiedHostRefusal: a tunnel's 200 in front of the
// host's 403 must not read as a list, even when the refusal carries a total.
func TestWalkReviewsRefusesAProxiedHostRefusal(t *testing.T) {
	t.Parallel()
	tunnel := "HTTP/1.1 200 Connection established\r\n\r\n"
	for name, head := range map[string]string{
		"proxied 403":   tunnel + "HTTP/2 403 \r\nX-Total-Count: 1\r\n\r\n",
		"proxied 500":   tunnel + "HTTP/1.1 100 Continue\r\n\r\nHTTP/2 500 \r\nX-Total-Count: 1\r\n\r\n",
		"direct 403":    "HTTP/2 403 \r\nX-Total-Count: 1\r\n\r\n",
		"direct 200 ok": "",
	} {
		pages, _, err := WalkReviews(func(int) (string, error) {
			if head == "" {
				return "HTTP/2 200 \r\nX-Total-Count: 1\r\n\r\n" + `[{"id":1}]`, nil
			}
			return head + `[{"id":1}]`, nil
		})
		if (name == "direct 200 ok") != (err == nil) {
			t.Errorf("%s: pages = %q, err = %v", name, pages, err)
		}
	}
}
