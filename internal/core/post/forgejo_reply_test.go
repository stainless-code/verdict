package postcore

import (
	"context"
	"strings"
	"testing"
)

const forgejoReplyRoute = "curl\x00--config\x00" + configPlaceholder + "\x00-sS\x00-i\x00" +
	"-H\x00Content-Type: application/json\x00-X\x00POST\x00--data-binary\x00@-\x00" + forgejoAPI + "/reviews/301/comments"

// forgejoReplyCommander scripts one submitted review (301) holding one thread
// whose root is comment 11, with the reply write answering as given.
func forgejoReplyCommander(t *testing.T, root, write string) *scriptCommander {
	t.Helper()
	return &scriptCommander{t: t, out: map[string]scriptResult{
		forgejoReviewsRoute:          forgejoReviewList(1, `[{"id":301,"state":"COMMENT"}]`),
		forgejoReviewComments("301"): {stdout: `[` + root + `]`},
		forgejoReplyRoute:            {stdout: write},
	}}
}

func forgejoRoot(extra string) string {
	return `{"id":11,"pull_request_review_id":301,"path":"a.go","user":{"login":"rev"},"created_at":"2026-01-01T00:00:00Z"` + extra + `}`
}

func TestForgejoReplyAnswersTheRootsReviewAndLine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, root, field string
		line              float64
	}{
		{name: "new side", root: forgejoRoot(`,"position":3,"original_position":0`), field: "new_position", line: 3},
		{name: "old side", root: forgejoRoot(`,"position":0,"original_position":4`), field: "old_position", line: 4},
	} {
		cmdr := forgejoReplyCommander(t, tc.root, forgejoAnswer("200 OK", `{"id":99}`))
		id, err := forgejoHost{}.replyThread(context.Background(), cmdr, forgejoEnv(), "acme/app", "7", "11", "11", "thanks")
		if err != nil || id != "99" {
			t.Fatalf("%s: id = %q, err = %v", tc.name, id, err)
		}
		doc := postedBodyDoc(t, cmdr, forgejoReplyRoute)
		if doc["body"] != "thanks" || doc["path"] != "a.go" || doc[tc.field] != tc.line || len(doc) != 3 {
			t.Errorf("%s: write body = %v", tc.name, doc)
		}
	}
}

func TestForgejoReplyReadsTheHostsStatusBehindAProxy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, answer string
		refused      bool
	}{
		{name: "direct 200", answer: forgejoAnswer("200 OK", `{"id":99}`)},
		{name: "proxied 200", answer: forgejoTunnel + forgejoAnswer("200 OK", `{"id":99}`)},
		{name: "proxied 403", answer: forgejoTunnel + forgejoAnswer("403 Forbidden", `{"message":"nope"}`), refused: true},
		{name: "direct 404", answer: forgejoAnswer("404 Not Found", `{"message":"gone"}`), refused: true},
		{name: "no id", answer: forgejoAnswer("200 OK", `{}`), refused: true},
		{name: "no answer", answer: "", refused: true},
	} {
		cmdr := forgejoReplyCommander(t, forgejoRoot(`,"position":3`), tc.answer)
		_, err := forgejoHost{}.replyThread(context.Background(), cmdr, forgejoEnv(), "acme/app", "7", "11", "11", "thanks")
		if (err != nil) != tc.refused {
			t.Errorf("%s: err = %v, want refused=%v", tc.name, err, tc.refused)
		}
	}
}

// TestForgejoReplyRefusesBeforeAnyWrite pins that a target it cannot place, or
// cannot validate, never reaches the host with the token.
func TestForgejoReplyRefusesBeforeAnyWrite(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, repo, pr, root, rootID string }{
		{name: "root not in the live threads", repo: "acme/app", pr: "7", root: forgejoRoot(`,"position":3`), rootID: "12"},
		{name: "no line", repo: "acme/app", pr: "7", root: forgejoRoot(``), rootID: "11"},
		{name: "no path", repo: "acme/app", pr: "7", root: `{"id":11,"pull_request_review_id":301,"position":3}`, rootID: "11"},
		{name: "no review", repo: "acme/app", pr: "7", root: `{"id":11,"path":"a.go","position":3}`, rootID: "11"},
		{name: "dotted repo", repo: "acme/..", pr: "7", root: forgejoRoot(`,"position":3`), rootID: "11"},
		{name: "traversing pr", repo: "acme/app", pr: "7/../../user", root: forgejoRoot(`,"position":3`), rootID: "11"},
		{name: "non-numeric review", repo: "acme/app", pr: "7", root: `{"id":11,"pull_request_review_id":"301/../x","path":"a.go","position":3}`, rootID: "11"},
		{name: "non-numeric root", repo: "acme/app", pr: "7", root: forgejoRoot(`,"position":3`), rootID: "11/../x"},
	} {
		cmdr := forgejoReplyCommander(t, tc.root, forgejoAnswer("200 OK", `{"id":99}`))
		_, err := forgejoHost{}.replyThread(context.Background(), cmdr, forgejoEnv(), tc.repo, tc.pr, tc.rootID, tc.rootID, "thanks")
		if err == nil || countCalls(cmdr, forgejoReplyRoute) != 0 {
			t.Errorf("%s: err = %v, write calls = %d; want a refusal before any write", tc.name, err, countCalls(cmdr, forgejoReplyRoute))
		}
	}
}

func TestForgejoReplyRefusesAnUnreadableThreadRead(t *testing.T) {
	t.Parallel()
	cmdr := forgejoReplyCommander(t, forgejoRoot(`,"position":3`), forgejoAnswer("200 OK", `{"id":99}`))
	cmdr.out[forgejoReviewComments("301")] = scriptResult{stdout: `not json`}
	_, err := forgejoHost{}.replyThread(context.Background(), cmdr, forgejoEnv(), "acme/app", "7", "11", "11", "x")
	if err == nil || !strings.Contains(err.Error(), "unreadable") || countCalls(cmdr, forgejoReplyRoute) != 0 {
		t.Errorf("err = %v, writes = %d", err, countCalls(cmdr, forgejoReplyRoute))
	}
}

func TestForgejoReplyIsRoutedThroughTheSeam(t *testing.T) {
	t.Parallel()
	if replierFor(providerForgejo) == nil {
		t.Fatal("forgejo has no replier")
	}
	if _, _, resolver := hostFor(providerForgejo); resolver != nil {
		t.Fatal("forgejo advertises a resolver it has no endpoint for")
	}
}
