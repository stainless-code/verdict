package postcore

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

func forgejoReviewsPage(page int) string {
	return forgejoReadPrefix + "-i\x00" + forgejoAPI + "/reviews?limit=50&page=" + strconv.Itoa(page)
}

// forgejoReviewList renders one review page as `curl -i` returns it; total
// counts the drafts the host filtered out of rows.
func forgejoReviewList(total int, rows string) scriptResult {
	return scriptResult{stdout: "HTTP/2 200 \r\ncontent-type: application/json\r\n" +
		"x-total-count: " + strconv.Itoa(total) + "\r\n\r\n" + rows}
}

func forgejoReviewComments(review string) string {
	return forgejoReadPrefix + forgejoAPI + "/reviews/" + review + "/comments"
}

const forgejoOpenComment = `[{"id":9,"path":"a.go","position":3}]`

func forgejoRecheck(t *testing.T, out map[string]scriptResult) (int, []string, error) {
	t.Helper()
	cmdr := &scriptCommander{t: t, out: out}
	open, _, err := recheckThreads(context.Background(), cmdr, forgejoEnv(), providerForgejo, "acme/app", "7", forgejoPostDir(t))
	calls := make([]string, 0, len(cmdr.calls))
	for _, call := range cmdr.calls {
		calls = append(calls, call[len(call)-1])
	}
	return open, calls, err
}

// TestForgejoRecheckReadsPastAHiddenPage: Forgejo pages first and then drops
// other users' drafts, so an empty page can have reviews behind it.
func TestForgejoRecheckReadsPastAHiddenPage(t *testing.T) {
	t.Parallel()
	open, calls, err := forgejoRecheck(t, map[string]scriptResult{
		forgejoReviewsPage(1):        forgejoReviewList(2, `[]`),
		forgejoReviewsPage(2):        forgejoReviewList(2, `[{"id":303,"state":"COMMENT"}]`),
		forgejoReviewComments("303"): {stdout: forgejoOpenComment},
	})
	if err != nil || open != 1 || len(calls) != 3 {
		t.Fatalf("recheck = %d, %v after %v; want the thread on the second page", open, err, calls)
	}
}

// TestForgejoRecheckFollowsACappedPageSize: a server may answer fewer rows
// than the limit asked for, so the limit says nothing about the page count.
func TestForgejoRecheckFollowsACappedPageSize(t *testing.T) {
	t.Parallel()
	open, calls, err := forgejoRecheck(t, map[string]scriptResult{
		forgejoReviewsPage(1):        forgejoReviewList(4, `[{"id":301,"state":"PENDING"},{"id":302,"state":"PENDING"}]`),
		forgejoReviewsPage(2):        forgejoReviewList(4, `[{"id":303,"state":"COMMENT"},{"id":304,"state":"PENDING"}]`),
		forgejoReviewComments("303"): {stdout: forgejoOpenComment},
	})
	if err != nil || open != 1 || len(calls) != 3 {
		t.Fatalf("recheck = %d, %v after %v; want two pages and the open thread", open, err, calls)
	}
}

// TestForgejoRecheckRefusesAListWithNoTotal: with no total there is no end to
// trust, so nothing is counted.
func TestForgejoRecheckRefusesAListWithNoTotal(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]string{
		"no header":      "HTTP/2 200 \r\ncontent-type: application/json\r\n\r\n[]",
		"not a number":   "HTTP/2 200 \r\nx-total-count: many\r\n\r\n[]",
		"disagreeing":    "HTTP/2 200 \r\nx-total-count: 1\r\nX-Total-Count: 2\r\n\r\n[]",
		"redirect":       "HTTP/2 302 \r\nx-total-count: 0\r\n\r\n[]",
		"no status line": `[]`,
	} {
		open, calls, err := forgejoRecheck(t, map[string]scriptResult{forgejoReviewsPage(1): {stdout: answer}})
		if err == nil || !strings.Contains(err.Error(), "X-Total-Count") || len(calls) != 1 {
			t.Errorf("%s: recheck = %d, %v after %v; want the missing total named", name, open, err, calls)
		}
	}
}

func TestForgejoRecheckRefusesPastTheReviewPageCap(t *testing.T) {
	t.Parallel()
	out := map[string]scriptResult{}
	for page := 1; page <= 101; page++ {
		out[forgejoReviewsPage(page)] = forgejoReviewList(1000, `[{"id":301,"state":"PENDING"}]`)
	}
	open, calls, err := forgejoRecheck(t, out)
	if err == nil || len(calls) != 100 {
		t.Fatalf("recheck = %d, %v after %d calls; want a refusal at the page cap", open, err, len(calls))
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
	open, _, err := forgejoRecheck(t, map[string]scriptResult{
		forgejoReviewsPage(1):        forgejoReviewList(1, `[{"id":301,"state":"COMMENT"}]`),
		forgejoReviewComments("301"): {stdout: comments},
	})
	if err != nil || open != 2 {
		t.Fatalf("recheck = %d, %v; want the left-side and line-9 conversations", open, err)
	}
}

// TestForgejoPublicationReadsPastAHiddenPage keeps a prior publication visible
// to the duplicate check.
func TestForgejoPublicationReadsPastAHiddenPage(t *testing.T) {
	t.Parallel()
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		forgejoReviewsPage(1):        forgejoReviewList(2, `[]`),
		forgejoReviewsPage(2):        forgejoReviewList(2, `[{"id":303,"state":"COMMENT","body":"two"}]`),
		forgejoReviewComments("303"): {stdout: `[]`},
	}}
	remote, err := forgejoHost{}.publication(context.Background(), cmdr, forgejoEnv(), "acme/app", "7")
	if err != nil || len(remote.reviews) != 1 {
		t.Fatalf("publication = %d review(s), %v; want the one on the second page", len(remote.reviews), err)
	}
}

// TestForgejoReadsReviewCommentsOnce: the endpoint takes no page and answers
// the whole list, so paging it would never end.
func TestForgejoReadsReviewCommentsOnce(t *testing.T) {
	t.Parallel()
	comments := "[" + strings.Repeat(`{"id":9,"path":"a.go","position":3},`, 59) + `{"id":9}]`
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		forgejoReviewsPage(1):        forgejoReviewList(1, `[{"id":301,"state":"COMMENT"}]`),
		forgejoReviewComments("301"): {stdout: comments},
	}}
	remote, err := forgejoHost{}.publication(context.Background(), cmdr, forgejoEnv(), "acme/app", "7")
	if err != nil || len(remote.comments) != 60 {
		t.Errorf("publication = %d comment(s), %v; want all 60", len(remote.comments), err)
	}
	links, err := forgejoHost{}.postedInlineURLs(context.Background(), cmdr, forgejoEnv(), "acme/app", "7", jq.NewObj("id", 301))
	if err != nil || len(links) != 60 {
		t.Errorf("inline links = %d, %v; want all 60", len(links), err)
	}
}

// TestForgejoThreadsKeepTheHostsStderr: a comment read that succeeds can still
// say something, and the sidecar the gates stage it into must carry it.
func TestForgejoThreadsKeepTheHostsStderr(t *testing.T) {
	t.Parallel()
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		forgejoReviewsPage(1):        forgejoReviewList(1, `[{"id":301,"state":"COMMENT"}]`),
		forgejoReviewComments("301"): {stdout: forgejoOpenComment, stderr: "warning: slow host"},
	}}
	threads, stderr, err := forgejoHost{}.threads(context.Background(), cmdr, forgejoEnv(), "acme/app", "7")
	if err != nil || len(threads) != 1 || !strings.Contains(stderr, "slow host") {
		t.Errorf("threads = %d, stderr = %q, err = %v; want the host's note kept", len(threads), stderr, err)
	}
}
