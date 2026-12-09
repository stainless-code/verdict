package fetchcore

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

// forgejoReviewList renders one review page as `curl -i` returns it; total
// counts the drafts the host filtered out of rows.
func forgejoReviewList(total int, rows string) scriptResult {
	return scriptResult{stdout: "HTTP/2 200 \r\nx-total-count: " + strconv.Itoa(total) + "\r\n\r\n" + rows}
}

func forgejoReviewPage(page int) string {
	return "curl\x00--config\x00-\x00-sf\x00-i\x00" + forgejoAPI + "/reviews?limit=50&page=" + strconv.Itoa(page)
}

func forgejoFeedSession(t *testing.T, out map[string]scriptResult) *session {
	t.Helper()
	s, _ := newTestSession(&scriptCommander{t: t, out: out})
	s.env = map[string]string{"FORGEJO_HOST": "https://example.invalid", "FORGEJO_TOKEN": "tok"}
	return s
}

// TestForgejoThreadFeedReadsPastAHiddenPage: Forgejo pages first and then
// drops other users' drafts, so an empty page can have reviews behind it.
func TestForgejoThreadFeedReadsPastAHiddenPage(t *testing.T) {
	t.Parallel()
	s := forgejoFeedSession(t, map[string]scriptResult{
		forgejoReviewPage(1):                            forgejoReviewList(2, `[]`),
		forgejoReviewPage(2):                            forgejoReviewList(2, `[{"id":8}]`),
		forgejoCall(forgejoAPI + "/reviews/8/comments"): {stdout: `[{"id":9,"path":"a.go","position":3,"body":"open","user":{"login":"bo"}}]`},
	})
	feed, truncated, err := forgejoThreadFeed(context.Background(), s, "o/r", "7", "")
	if err != nil || truncated || len(feed) != 1 || feed[0].ID != "9" {
		t.Fatalf("feed = %+v, truncated %v, %v; want the thread on the second page", feed, truncated, err)
	}
}

// TestForgejoReviewListWithNoTotalRefuses: neither the refresh nor fetch
// writes a feed from a list with no end to trust.
func TestForgejoReviewListWithNoTotalRefuses(t *testing.T) {
	t.Parallel()
	out := map[string]scriptResult{forgejoReviewPage(1): {stdout: "HTTP/2 200 \r\n\r\n[]"}}
	_, _, feedErr := forgejoThreadFeed(context.Background(), forgejoFeedSession(t, out), "o/r", "7", "")
	dir := t.TempDir() + "/7"
	fetchErr := forgejoThreads(context.Background(), forgejoFeedSession(t, out), dir, forgejoCred(t), forgejoAPI, "7", `{}`)
	for name, err := range map[string]error{"threads": feedErr, "fetch": fetchErr} {
		if err == nil || !strings.Contains(err.Error(), "X-Total-Count") {
			t.Errorf("%s: err = %v, want the missing total named", name, err)
		}
	}
}

// TestForgejoReviewListReadsTheHostsStatusBehindAProxy: a tunnel's 200 never
// stands for the host's answer. A proxied 403 refuses on both fetch paths, and
// a direct or a proxied 200 reads.
func TestForgejoReviewListReadsTheHostsStatusBehindAProxy(t *testing.T) {
	t.Parallel()
	tunnel := "HTTP/1.1 200 Connection established\r\n\r\n"
	ok := "HTTP/2 200 \r\nx-total-count: 0\r\n\r\n[]"
	denied := "HTTP/2 403 \r\nx-total-count: 0\r\n\r\n{\"message\":\"no\"}"
	for _, tc := range []struct {
		name, answer string
		refused      bool
	}{
		{name: "direct 200", answer: ok},
		{name: "proxied 200", answer: tunnel + ok},
		{name: "proxied 403", answer: tunnel + denied, refused: true},
		{name: "direct 403", answer: denied, refused: true},
	} {
		out := map[string]scriptResult{forgejoReviewPage(1): {stdout: tc.answer}}
		_, _, feedErr := forgejoThreadFeed(context.Background(), forgejoFeedSession(t, out), "o/r", "7", "")
		fetchErr := forgejoThreads(context.Background(), forgejoFeedSession(t, out), t.TempDir(), forgejoCred(t), forgejoAPI, "7", `{}`)
		for name, err := range map[string]error{"threads": feedErr, "fetch": fetchErr} {
			if (err != nil) != tc.refused {
				t.Errorf("%s %s: err = %v, want refused=%v", tc.name, name, err, tc.refused)
			}
		}
	}
}
