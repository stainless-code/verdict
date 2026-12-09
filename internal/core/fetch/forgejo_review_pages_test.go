package fetchcore

import (
	"context"
	"testing"
)

// TestForgejoThreadFeedReadsPastAShortReviewPage: Forgejo drops other users'
// drafts after paging, so a short page can have more reviews behind it.
func TestForgejoThreadFeedReadsPastAShortReviewPage(t *testing.T) {
	t.Parallel()
	api := "https://example.invalid/api/v1/repos/o/r/pulls/7"
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		forgejoCall(api + "/reviews?limit=50&page=1"): {stdout: `[{"id":7}]`},
		forgejoCall(api + "/reviews?limit=50&page=2"): {stdout: `[{"id":8}]`},
		forgejoCall(api + "/reviews?limit=50&page=3"): {stdout: `[]`},
		forgejoCall(api + "/reviews/7/comments"):      {stdout: `[]`},
		forgejoCall(api + "/reviews/8/comments"):      {stdout: `[{"id":9,"path":"a.go","position":3,"body":"open","user":{"login":"bo"}}]`},
	}}
	s, _ := newTestSession(cmdr)
	s.env = map[string]string{"FORGEJO_HOST": "https://example.invalid", "FORGEJO_TOKEN": "tok"}
	feed, truncated, err := forgejoThreadFeed(context.Background(), s, "o/r", "7", "")
	if err != nil || truncated || len(feed) != 1 || feed[0].ID != "9" {
		t.Fatalf("feed = %+v, truncated %v, %v; want the thread on the second page", feed, truncated, err)
	}
}
