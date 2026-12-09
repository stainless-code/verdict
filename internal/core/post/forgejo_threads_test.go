package postcore

import (
	"context"
	"strconv"
	"testing"
)

func forgejoReviewsPage(page int) string {
	return forgejoReadPrefix + forgejoAPI + "/reviews?limit=50&page=" + strconv.Itoa(page)
}

func forgejoReviewComments(review string) string {
	return forgejoReadPrefix + forgejoAPI + "/reviews/" + review + "/comments"
}

// TestForgejoRecheckReadsEveryReviewPage: Forgejo drops other users' drafts
// after paging, so a short page can have more reviews behind it.
func TestForgejoRecheckReadsEveryReviewPage(t *testing.T) {
	t.Parallel()
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		forgejoReviewsPage(1):        {stdout: `[{"id":301,"state":"COMMENT"}]`},
		forgejoReviewsPage(2):        {stdout: `[{"id":303,"state":"REQUEST_CHANGES"}]`},
		forgejoReviewsPage(3):        {stdout: `[]`},
		forgejoReviewComments("301"): {stdout: `[]`},
		forgejoReviewComments("303"): {stdout: `[{"id":9,"path":"a.go","position":3}]`},
	}}
	open, _, err := forgejoHost{}.recheck(context.Background(), cmdr, forgejoEnv(), "acme/app", "7", forgejoPostDir(t))
	if err != nil || open != 1 {
		t.Fatalf("recheck = %d, %v; want the thread on the second page", open, err)
	}
}

func TestForgejoRecheckRefusesPastTheReviewPageCap(t *testing.T) {
	t.Parallel()
	out := map[string]scriptResult{forgejoReviewComments("301"): {stdout: `[]`}}
	for page := 1; page <= 101; page++ {
		out[forgejoReviewsPage(page)] = scriptResult{stdout: `[{"id":301,"state":"COMMENT"}]`}
	}
	cmdr := &scriptCommander{t: t, out: out}
	open, _, err := forgejoHost{}.recheck(context.Background(), cmdr, forgejoEnv(), "acme/app", "7", forgejoPostDir(t))
	if err == nil {
		t.Fatalf("recheck = %d with no error, want a refusal at the page cap", open)
	}
	if len(cmdr.calls) != 100 {
		t.Errorf("calls = %d, want the 100 capped review pages", len(cmdr.calls))
	}
}

// TestForgejoRecheckCountsOneThreadPerConversation: only a conversation's first
// comment ever carries the resolver.
func TestForgejoRecheckCountsOneThreadPerConversation(t *testing.T) {
	t.Parallel()
	comments := `[
	 {"id":2,"pull_request_review_id":301,"path":"a.go","position":4,"created_at":"2026-11-01T11:00:00Z"},
	 {"id":1,"pull_request_review_id":301,"path":"a.go","position":4,"created_at":"2026-11-01T10:00:00Z","resolver":{"login":"rev"}},
	 {"id":3,"pull_request_review_id":301,"path":"a.go","position":0,"original_position":4,"created_at":"2026-11-01T10:00:00Z"},
	 {"id":4,"pull_request_review_id":301,"path":"a.go","position":9,"created_at":"2026-11-01T10:00:00Z"},
	 {"id":5,"pull_request_review_id":301,"path":"a.go","position":9,"created_at":"2026-11-01T11:00:00Z","resolver":{"login":"rev"}}
	]`
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		forgejoReviewsPage(1):        {stdout: `[{"id":301,"state":"COMMENT"}]`},
		forgejoReviewsPage(2):        {stdout: `[]`},
		forgejoReviewComments("301"): {stdout: comments},
	}}
	open, _, err := forgejoHost{}.recheck(context.Background(), cmdr, forgejoEnv(), "acme/app", "7", forgejoPostDir(t))
	if err != nil || open != 2 {
		t.Fatalf("recheck = %d, %v; want the left-side and line-9 conversations", open, err)
	}
}

// TestForgejoPublicationReadsEveryReviewPage keeps a prior publication visible
// to the duplicate check behind a short page.
func TestForgejoPublicationReadsEveryReviewPage(t *testing.T) {
	t.Parallel()
	base := forgejoReadPrefix + forgejoAPI + "/reviews?limit=50&page="
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		base + "1":                   {stdout: `[{"id":301,"state":"COMMENT","body":"one"}]`},
		base + "2":                   {stdout: `[{"id":303,"state":"COMMENT","body":"two"}]`},
		base + "3":                   {stdout: `[]`},
		forgejoReviewComments("301"): {stdout: `[]`},
		forgejoReviewComments("303"): {stdout: `[]`},
	}}
	remote, err := forgejoHost{}.publication(context.Background(), cmdr, forgejoEnv(), "acme/app", "7")
	if err != nil || len(remote.reviews) != 2 {
		t.Fatalf("publication = %d review(s), %v; want both pages", len(remote.reviews), err)
	}
}
