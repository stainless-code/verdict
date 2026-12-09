package forgejo

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

const sha40 = "0123456789abcdef0123456789abcdef01234567"

func TestResolveRefusesATargetThatCouldAddressAnotherEndpoint(t *testing.T) {
	t.Parallel()
	env := map[string]string{EnvHost: "https://fj.example", EnvToken: "t"}
	for _, tc := range []struct{ repo, pr string }{
		{"acme/app", "7/../../user"},
		{"acme/app", "0"},
		{"acme/app", "-1"},
		{"acme/app", ""},
		{"acme/app", "07x"},
		{"acme", "7"},
		{"", "7"},
		{"acme/app/extra", "7"},
		{"acme/..", "7"},
		{"../app", "7"},
		{"./app", "7"},
		{"acme/app?x=1", "7"},
		{"acme/app#frag", "7"},
		{"acme/ap p", "7"},
		{"acme/ap%2Fp", "7"},
		{"acme\\app", "7"},
	} {
		_, base, ref := Resolve(env, tc.repo, tc.pr)
		if ref == nil || ref.Code != CodeBadTarget || base != "" {
			t.Errorf("Resolve(%q, %q) = %q, %v; want a bad-target refusal", tc.repo, tc.pr, base, ref)
		}
	}
	_, base, ref := Resolve(env, "acme/my-app_2.x", "7")
	if ref != nil || base != "https://fj.example/api/v1/repos/acme/my-app_2.x/pulls/7" {
		t.Errorf("Resolve of a plain target = %q, %v", base, ref)
	}
}

func pullJSON(state, merged, draft, mergeable string) string {
	return `{"state":` + state + `,"merged":` + merged + `,"draft":` + draft + `,"mergeable":` + mergeable +
		`,"body":"b","head":{"sha":"` + sha40 + `"}}`
}

// mergeableWord renders the tri-state flag so a table can name it.
func mergeableWord(doc *PullDoc) string {
	if doc.Mergeable == nil {
		return "nil"
	}
	return strconv.FormatBool(*doc.Mergeable)
}

func TestDecodePullDocFoldsTheState(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		raw, state, mergeable string
		draft                 bool
	}{
		{pullJSON(`"open"`, "false", "false", "true"), StateOpen, "true", false},
		{pullJSON(`"open"`, "false", "true", "false"), StateOpen, "false", true},
		{pullJSON(`"closed"`, "false", "false", "false"), StateClosed, "false", false},
		{pullJSON(`"closed"`, "true", "false", "false"), StateMerged, "false", false},
		{pullJSON(`"open"`, "false", "false", "null"), StateOpen, "nil", false},
	} {
		doc, ok := DecodePullDoc(tc.raw)
		got := PullDoc{State: doc.State, Draft: doc.Draft, Head: doc.Head, Body: doc.Body}
		want := PullDoc{State: tc.state, Draft: tc.draft, Head: sha40, Body: "b"}
		if !ok || got != want || mergeableWord(&doc) != tc.mergeable {
			t.Errorf("%s: %+v ok=%v", tc.raw, doc, ok)
		}
	}
}

func TestDecodePullDocRefusesAShapelessRead(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		``, `[]`, `{}`, `null`,
		pullJSON(`"bogus"`, "false", "false", "true"),
		pullJSON(`null`, "false", "false", "true"),
		pullJSON(`"open"`, "null", "false", "true"),
		pullJSON(`"open"`, "false", "null", "true"),
		`{"state":"open","merged":false,"draft":false,"head":{"sha":"abc"}}`,
		`{"state":"open","merged":false,"draft":false}`,
	} {
		if doc, ok := DecodePullDoc(raw); ok {
			t.Errorf("%q read as %+v", raw, doc)
		}
	}
}

func statusPage(total int, rows ...string) string {
	return "HTTP/2 200 \r\nX-Total-Count: " + strconv.Itoa(total) + "\r\n\r\n{\"total_count\":" + strconv.Itoa(len(rows)) +
		",\"statuses\":[" + strings.Join(rows, ",") + "]}"
}

func status(context, state string) string {
	return `{"context":"` + context + `","status":"` + state + `"}`
}

func TestWalkStatuses(t *testing.T) {
	t.Parallel()
	tunnel := "HTTP/1.1 200 Connection established\r\n\r\n"
	for _, tc := range []struct {
		name    string
		answers []string
		want    int
		fails   bool
	}{
		{name: "empty answer", answers: []string{"HTTP/2 200 \r\n\r\n{}"}},
		{name: "empty list", answers: []string{"HTTP/2 200 \r\n\r\n{\"statuses\":null}"}},
		{name: "one page", answers: []string{statusPage(2, status("a", "success"), status("b", "pending"))}, want: 2},
		{name: "proxied page", answers: []string{tunnel + statusPage(1, status("a", "success"))}, want: 1},
		{name: "two pages", want: 3, answers: []string{statusPage(3, status("a", "success"), status("b", "failure")), statusPage(3, status("c", "warning"))}},
		{name: "proxied 403", answers: []string{tunnel + "HTTP/2 403 \r\n\r\n{\"message\":\"no\"}"}, fails: true},
		{name: "rows without a total", answers: []string{"HTTP/2 200 \r\n\r\n{\"statuses\":[" + status("a", "success") + "]}"}, fails: true},
		{name: "second page empty", answers: []string{statusPage(3, status("a", "success"), status("b", "success")), "HTTP/2 200 \r\n\r\n{}"}, fails: true},
		{name: "total below rows", answers: []string{statusPage(1, status("a", "success"), status("b", "success"))}, fails: true},
		{name: "no context", answers: []string{statusPage(1, `{"status":"success"}`)}, fails: true},
		{name: "not an object", answers: []string{"HTTP/2 200 \r\nX-Total-Count: 1\r\n\r\n[]"}, fails: true},
		{name: "no status line", answers: []string{"{}"}, fails: true},
		{name: "empty object with a zero count", answers: []string{"HTTP/2 200 \r\n\r\n{\"total_count\":0,\"statuses\":[]}"}},
		{name: "null body without a total", answers: []string{"HTTP/2 200 \r\n\r\nnull"}, fails: true},
		{name: "list body without a total", answers: []string{"HTTP/2 200 \r\n\r\n[]"}, fails: true},
		{name: "null body with a total", answers: []string{"HTTP/2 200 \r\nX-Total-Count: 0\r\n\r\nnull"}, fails: true},
		{name: "claims rows it does not carry", answers: []string{"HTTP/2 200 \r\n\r\n{\"total_count\":3,\"statuses\":[]}"}, fails: true},
	} {
		page := 0
		got, err := WalkStatuses(func(int) (string, error) {
			defer func() { page++ }()
			return tc.answers[min(page, len(tc.answers)-1)], nil
		})
		if (err != nil) != tc.fails || len(got) != tc.want {
			t.Errorf("%s: %d statuses, err = %v; want %d, fails=%v", tc.name, len(got), err, tc.want, tc.fails)
		}
	}
}

const pullBase = "https://fj.example/api/v1/repos/acme/app/pulls/7"

// notWholeCommits are values that must never reach a URL path.
var notWholeCommits = []string{"", "abc", sha40 + "/../x", strings.ToUpper(sha40), sha40[:39] + "g"}

func TestStatusPageURLTakesOnlyAWholeCommit(t *testing.T) {
	t.Parallel()
	want := "https://fj.example/api/v1/repos/acme/app/commits/" + sha40 + "/status?limit=50&page=2"
	if url, ok := StatusPageURL(pullBase, sha40, 2); !ok || url != want {
		t.Errorf("status url = %q, %v", url, ok)
	}
	for _, bad := range notWholeCommits {
		if _, ok := StatusPageURL(pullBase, bad, 1); ok {
			t.Errorf("status url accepted %q", bad)
		}
	}
}

func TestCompareURLTakesOnlyWholeCommits(t *testing.T) {
	t.Parallel()
	if url, ok := CompareURL(pullBase, sha40, sha40); !ok || !strings.HasSuffix(url, "/compare/"+sha40+"..."+sha40) {
		t.Errorf("compare url = %q, %v", url, ok)
	}
	for _, bad := range notWholeCommits {
		if _, ok := CompareURL(pullBase, bad, sha40); ok {
			t.Errorf("compare url accepted %q", bad)
		}
		if _, ok := CompareURL(pullBase, sha40, bad); ok {
			t.Errorf("compare url accepted %q as the head", bad)
		}
	}
}

func TestCheckVerdictFailsClosedOnAnUnknownState(t *testing.T) {
	t.Parallel()
	for state, want := range map[string][3]bool{
		"pending": {false, false, true}, "success": {true, true, true}, "skipped": {true, true, true},
		"failure": {true, false, true}, "error": {true, false, true}, "warning": {true, false, true},
		"": {false, false, false}, "SUCCESS": {false, false, false}, "neutral": {false, false, false},
	} {
		terminal, passed, known := CheckVerdict(state)
		if [3]bool{terminal, passed, known} != want {
			t.Errorf("%q = %v %v %v, want %v", state, terminal, passed, known, want)
		}
	}
}

func TestDecodeReactions(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string][]Reaction{
		`null`: {},
		`[{"user":{"login":"bo"},"content":"+1"},{"user":{"login":"cy"},"content":"-1"}]`: {{Login: "bo", Content: "+1"}, {Login: "cy", Content: "-1"}},
	} {
		if got, ok := DecodeReactions(raw); !ok || !slices.Equal(got, want) {
			t.Errorf("%s = %v, %v; want %v", raw, got, ok, want)
		}
	}
	for _, raw := range []string{``, `{}`, `[{"content":"+1"}]`, `[{"user":{"login":"bo"}}]`, `[{"user":{"login":""},"content":"+1"}]`} {
		if _, ok := DecodeReactions(raw); ok {
			t.Errorf("%q read as reactions", raw)
		}
	}
}

func TestDecodeCompareFiles(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string][]string{
		`{"files":[{"filename":"a.go"},{"filename":"b/c.go"}]}`: {"a.go", "b/c.go"},
		`{"files":[]}`: {},
	} {
		if got, ok := DecodeCompareFiles(raw); !ok || !slices.Equal(got, want) {
			t.Errorf("%s = %v, %v; want %v", raw, got, ok, want)
		}
	}
	for _, raw := range []string{``, `{}`, `{"files":null}`, `{"files":[{"filename":""}]}`, `[]`} {
		if _, ok := DecodeCompareFiles(raw); ok {
			t.Errorf("%q read as files", raw)
		}
	}
}

func TestIssueURLsAreScoped(t *testing.T) {
	t.Parallel()
	if got := IssueCommentsURL(pullBase); got != "https://fj.example/api/v1/repos/acme/app/issues/7/comments" {
		t.Errorf("issue comments = %q", got)
	}
	if got, ok := CommentURL(pullBase, "42"); !ok || got != "https://fj.example/api/v1/repos/acme/app/issues/comments/42" {
		t.Errorf("comment = %q, %v", got, ok)
	}
}

func TestIssueURLsAreNumeric(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"", "0", "-3", "4/2", "../x", "07", "4?x", "x"} {
		_, comment := CommentURL(pullBase, id)
		_, reactions := ReactionsURL(pullBase, id)
		_, review := ReviewCommentsURL(pullBase, id)
		if comment || reactions || review {
			t.Errorf("%q accepted: comment=%v reactions=%v review=%v", id, comment, reactions, review)
		}
	}
}
