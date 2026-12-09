package postcore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

const (
	bitbucketResolveRoute = bitbucketWritePrefix + bitbucketAPI + "/comments/5/resolve"
	bitbucketShortHead    = "aaaaaaaaaaaa"
	bitbucketCommitRoute  = bitbucketReadPrefix + "https://api.bitbucket.org/2.0/repositories/acme/app/commit/" +
		bitbucketShortHead
)

func bitbucketResolve(cmdr Commander, repo, pr, thread string) string {
	if ref := ResolveThread(context.Background(), cmdr, providerBitbucket, bitbucketEnv(), repo, pr, thread); ref != nil {
		return ref.Code + ": " + ref.Message
	}
	return ""
}

func bitbucketReply(cmdr Commander, repo, pr, root string) (string, string) {
	id, ref := ReplyThread(context.Background(), cmdr, providerBitbucket, bitbucketEnv(), repo, pr, root, root, "fixed")
	if ref != nil {
		return id, ref.Code + ": " + ref.Message
	}
	return id, ""
}

// TestBitbucketResolve pins that done means the host said resolved, now or
// already, and nothing else.
func TestBitbucketResolve(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status, want string
	}{
		{status: "200 OK"},
		{status: "409 Conflict"},
		{status: "403 Forbidden", want: "not a top-level comment"},
		{status: "404 Not Found", want: "did not resolve comment 5"},
		{status: "500 Internal Server Error", want: "did not resolve comment 5"},
	} {
		cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
			bitbucketResolveRoute: {stdout: bitbucketAnswer(tc.status, `{}`)},
		}}
		got := bitbucketResolve(cmdr, "acme/app", "7", "5")
		if (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.status, got, tc.want)
		}
	}
}

// bitbucketTunnel is what curl prints first when it reaches the host through
// an HTTPS proxy: the proxy's own answer, before the host's.
const bitbucketTunnel = "HTTP/1.1 200 Connection established\r\n\r\n"

// TestBitbucketWritesReadTheHostsStatusBehindAProxy pins that a tunnel answer
// is never taken for the host's: a proxied 403 refuses, a proxied 200 and a
// direct 200 succeed.
func TestBitbucketWritesReadTheHostsStatusBehindAProxy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, answer string
		refused      bool
	}{
		{name: "direct 200", answer: bitbucketAnswer("200 OK", `{}`)},
		{name: "proxied 200", answer: bitbucketTunnel + bitbucketAnswer("200 OK", `{}`)},
		{name: "proxied 403", answer: bitbucketTunnel + bitbucketAnswer("403 Forbidden", `{}`), refused: true},
		{name: "proxied 404", answer: bitbucketTunnel + bitbucketAnswer("404 Not Found", `{}`), refused: true},
		{name: "proxied 100 then 403", answer: bitbucketTunnel + "HTTP/1.1 100 Continue\r\n\r\n" +
			bitbucketAnswer("403 Forbidden", `{}`), refused: true},
	} {
		cmdr := &scriptCommander{t: t, out: map[string]scriptResult{bitbucketResolveRoute: {stdout: tc.answer}}}
		if got := bitbucketResolve(cmdr, "acme/app", "7", "5"); (got != "") != tc.refused {
			t.Errorf("%s: resolve %q, want refused=%v", tc.name, got, tc.refused)
		}
	}
	reply := &scriptCommander{t: t, out: map[string]scriptResult{
		bitbucketWriteRoute: {stdout: bitbucketTunnel + bitbucketAnswer("403 Forbidden", `{}`)},
	}}
	if _, got := bitbucketReply(reply, "acme/app", "7", "5"); !strings.Contains(got, "not a top-level comment") {
		t.Errorf("a proxied 403 reply read as %q", got)
	}
}

func TestBitbucketResolveWithNoAnswerRefuses(t *testing.T) {
	t.Parallel()
	for _, answer := range []scriptResult{{}, {stdout: "garbage"}, {stderr: "curl: (7) refused", fail: true}} {
		cmdr := &scriptCommander{t: t, out: map[string]scriptResult{bitbucketResolveRoute: answer}}
		if got := bitbucketResolve(cmdr, "acme/app", "7", "5"); got == "" {
			t.Errorf("%+v read as resolved", answer)
		}
	}
}

// TestBitbucketThreadWritesCheckTheTarget pins that nothing reaches the host,
// token included, for a target that could address another endpoint.
func TestBitbucketThreadWritesCheckTheTarget(t *testing.T) {
	t.Parallel()
	for _, target := range [][3]string{
		{"acme/app", "7", "5/resolve"},
		{"acme/app", "7", "../../../user"},
		{"acme/app", "7", ""},
		{"acme/app", "7", "-1"},
		{"acme/app", "7/../../user", "5"},
		{"acme/app/../x", "7", "5"},
	} {
		cmdr := &scriptCommander{t: t, out: map[string]scriptResult{}}
		resolve := bitbucketResolve(cmdr, target[0], target[1], target[2])
		_, reply := bitbucketReply(cmdr, target[0], target[1], target[2])
		if !strings.HasPrefix(resolve, "bad-target") || !strings.HasPrefix(reply, "bad-target") || len(cmdr.calls) != 0 {
			t.Errorf("%v: resolve %q, reply %q, %d call(s)", target, resolve, reply, len(cmdr.calls))
		}
	}
}

func TestBitbucketReplyNamesItsParent(t *testing.T) {
	t.Parallel()
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		bitbucketWriteRoute: {stdout: bitbucketAnswer("201 Created", `{"id":91}`)},
	}}
	id, refusal := bitbucketReply(cmdr, "acme/app", "7", "5")
	if id != "91" || refusal != "" {
		t.Fatalf("id %q, refusal %q", id, refusal)
	}
	var sent struct {
		Content struct {
			Raw string `json:"raw"`
		} `json:"content"`
		Parent struct {
			ID int `json:"id"`
		} `json:"parent"`
	}
	if err := json.Unmarshal([]byte(cmdr.stdin[0]), &sent); err != nil || sent.Parent.ID != 5 || sent.Content.Raw != "fixed" {
		t.Fatalf("sent %q: %v", cmdr.stdin[0], err)
	}
}

func TestBitbucketReplyRefusals(t *testing.T) {
	t.Parallel()
	for answer, want := range map[string]string{
		bitbucketAnswer("403 Forbidden", `{}`):     "not a top-level comment",
		bitbucketAnswer("409 Conflict", `{}`):      "did not reply to comment 5",
		bitbucketAnswer("201 Created", `{}`):       "no id",
		bitbucketAnswer("201 Created", `not json`): "unreadable",
		"garbage": "did not answer",
		bitbucketAnswer("500 Server Error", `{"a":1}`): "HTTP 500",
	} {
		cmdr := &scriptCommander{t: t, out: map[string]scriptResult{bitbucketWriteRoute: {stdout: answer}}}
		if id, got := bitbucketReply(cmdr, "acme/app", "7", "5"); id != "" || !strings.Contains(got, want) {
			t.Errorf("%q: id %q, refusal %q, want %q", answer, id, got, want)
		}
	}
}

func bitbucketShortCommander(t *testing.T, commit scriptResult) *scriptCommander {
	t.Helper()
	cmdr := bitbucketCommander(t, bitbucketAnswer("201 Created", bitbucketCreated(501)))
	cmdr.out[bitbucketPRRoute] = scriptResult{stdout: bitbucketPRJSON(bitbucketShortHead)}
	cmdr.out[bitbucketCommitRoute] = commit
	return cmdr
}

// TestBitbucketApprovalComparesWholeHashes pins that an abbreviated head is
// resolved before an approval, and refuses it when it cannot be.
func TestBitbucketApprovalComparesWholeHashes(t *testing.T) {
	t.Parallel()
	other := bitbucketShortHead + strings.Repeat("b", 28)
	for _, tc := range []struct {
		name, commitID, want string
		commit               scriptResult
		approvals            int
	}{
		{name: "resolved", commitID: bitbucketHead, commit: scriptResult{stdout: `{"hash":"` + bitbucketHead + `"}`}, approvals: 1},
		{
			name: "same prefix, other commit", commitID: bitbucketHead,
			commit: scriptResult{stdout: `{"hash":"` + other + `"}`}, want: "head moved",
		},
		{name: "unresolved", commitID: bitbucketHead, commit: scriptResult{fail: true}, want: "could not be resolved"},
		{name: "both abbreviated", commitID: bitbucketShortHead, commit: scriptResult{fail: true}, want: "could not be resolved"},
	} {
		cmdr := bitbucketShortCommander(t, tc.commit)
		payload := strings.ReplaceAll(bitbucketPayload(eventApprove, ""), bitbucketHead, tc.commitID)
		attempt := bitbucketPost(t, cmdr, bitbucketPostDir(t), payload)
		approvals, writes := countCalls(cmdr, bitbucketApproveRoute), countCalls(cmdr, bitbucketWriteRoute)
		if approvals != tc.approvals || writes != tc.approvals || !strings.Contains(attempt.message, tc.want) {
			t.Errorf("%s: %d approval(s), %d write(s), %q", tc.name, approvals, writes, attempt.message)
		}
	}
}

func TestBitbucketCommentPostsOnAnUnresolvedHead(t *testing.T) {
	t.Parallel()
	cmdr := bitbucketShortCommander(t, scriptResult{fail: true})
	attempt := bitbucketPost(t, cmdr, bitbucketPostDir(t), bitbucketPayload("COMMENT", ""))
	if !attempt.ok || countCalls(cmdr, bitbucketApproveRoute) != 0 {
		t.Fatalf("a comment post refused: %s", attempt.message)
	}
}

// TestBitbucketPostKeepsOneSpellingOfTheHead: a bundle that recorded the head
// abbreviated cannot be posted once the host's head resolves in full, because
// a retry would compare two spellings of one head; both abbreviated still
// posts, and so does a bundle that recorded the head whole.
func TestBitbucketPostKeepsOneSpellingOfTheHead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, commitID string
		commit         scriptResult
		posted         bool
	}{
		{
			name: "bundle abbreviated, host resolves", commitID: bitbucketShortHead,
			commit: scriptResult{stdout: `{"hash":"` + bitbucketHead + `"}`},
		},
		{name: "both abbreviated", commitID: bitbucketShortHead, commit: scriptResult{fail: true}, posted: true},
		{
			name: "bundle whole, host resolves", commitID: bitbucketHead,
			commit: scriptResult{stdout: `{"hash":"` + bitbucketHead + `"}`}, posted: true,
		},
	} {
		cmdr := bitbucketShortCommander(t, tc.commit)
		payload := strings.ReplaceAll(bitbucketPayload("COMMENT", ""), bitbucketHead, tc.commitID)
		attempt := bitbucketPost(t, cmdr, bitbucketPostDir(t), payload)
		if attempt.ok != tc.posted || (!tc.posted && (countCalls(cmdr, bitbucketWriteRoute) != 0 || !strings.Contains(attempt.message, "re-fetch"))) {
			t.Errorf("%s: ok %v, writes %d, %q", tc.name, attempt.ok, countCalls(cmdr, bitbucketWriteRoute), attempt.message)
		}
	}
}

func TestBitbucketLiveHeadIsWholeOrUnknown(t *testing.T) {
	t.Parallel()
	cmdr := bitbucketShortCommander(t, scriptResult{stdout: `{"hash":"` + bitbucketHead + `"}`})
	head, err := bitbucketHost{}.liveSHA(context.Background(), cmdr, bitbucketEnv(), "acme/app", "7")
	if err != nil || head != bitbucketHead {
		t.Errorf("head %q, %v", head, err)
	}
	cmdr = bitbucketShortCommander(t, scriptResult{fail: true})
	if head, err = (bitbucketHost{}).liveSHA(context.Background(), cmdr, bitbucketEnv(), "acme/app", "7"); err == nil || head != "" {
		t.Errorf("an unresolved head read as %q, %v", head, err)
	}
}
