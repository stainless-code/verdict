package forgejo_test

import (
	"slices"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/curlauth"
	"github.com/stainless-code/verdict/internal/forgejo"
)

// env is the resolved environment every case starts from.
func env() map[string]string {
	return map[string]string{
		forgejo.EnvHost:  "https://forgejo.invalid",
		forgejo.EnvToken: "eval-token",
	}
}

// TestResolve pins the credential config and the pull-scoped base: the two
// literals a read and a write must share, with no credential in the argv.
func TestResolve(t *testing.T) {
	t.Parallel()
	auth, base, ref := forgejo.Resolve(env(), "acme/app", "7")
	if ref != nil {
		t.Fatalf("Resolve refusal: %s: %s", ref.Code, ref.Message)
	}
	if want := "header = \"Authorization: token eval-token\"\n"; auth.Stdin() != want {
		t.Errorf("config = %q, want %q", auth.Stdin(), want)
	}
	argv, _ := auth.StdinArgv("-sf", "https://forgejo.invalid/api/v1")
	if want := []string{"--config", "-", "-sf", "https://forgejo.invalid/api/v1"}; !slices.Equal(argv, want) {
		t.Errorf("argv = %q, want %q", argv, want)
	}
	if want := "https://forgejo.invalid/api/v1/repos/acme/app/pulls/7"; base != want {
		t.Errorf("base = %q, want %q", base, want)
	}
}

// TestResolveGatesTheEnvironment proves each missing variable refuses with the
// published code and names the variable, before any URL is built.
func TestResolveGatesTheEnvironment(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		dropped string
		want    string
	}{
		{name: "no host", dropped: forgejo.EnvHost, want: "forgejo needs FORGEJO_HOST=https://host and FORGEJO_TOKEN set"},
		{name: "no token", dropped: forgejo.EnvToken, want: "forgejo needs FORGEJO_TOKEN set (app token with repo read)"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := env()
			delete(e, tc.dropped)
			auth, base, ref := forgejo.Resolve(e, "acme/app", "7")
			assertResolveRefused(t, tc.dropped, tc.want, auth, base, ref)
		})
	}
}

// assertResolveRefused checks one refused gate: the published code, the exact
// sentence, and the zero values a caller must never build a URL from.
func assertResolveRefused(t *testing.T, dropped, want string, auth curlauth.Credential, base string, ref *core.RefusalError) {
	t.Helper()
	if ref == nil {
		t.Fatalf("Resolve accepted an environment without %s", dropped)
	}
	if ref.Code != "auth-missing" {
		t.Errorf("code = %q, want auth-missing", ref.Code)
	}
	if ref.Message != want {
		t.Errorf("message = %q, want %q", ref.Message, want)
	}
	if auth.Stdin() != "" || base != "" {
		t.Errorf("refused Resolve returned config=%q base=%q", auth.Stdin(), base)
	}
}

// TestRepoScopedURLsSurviveANameCalledPulls: the pull number is always the
// last segment, so an owner or repository named `pulls` still derives the right
// repository base. Cutting at the first `/pulls/` addressed another endpoint.
func TestRepoScopedURLsSurviveANameCalledPulls(t *testing.T) {
	t.Parallel()
	for _, repo := range []string{"pulls/app", "acme/pulls", "pulls/pulls"} {
		_, base, ref := forgejo.Resolve(env(), repo, "7")
		if ref != nil {
			t.Fatalf("%s refused: %v", repo, ref)
		}
		comment, ok := forgejo.CommentURL(base, "42")
		root := "https://forgejo.invalid/api/v1/repos/" + repo
		got := []string{forgejo.RepoURL(base), forgejo.IssueCommentsURL(base), comment}
		want := []string{root, root + "/issues/7/comments", root + "/issues/comments/42"}
		if !ok || !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", repo, got, want)
		}
	}
}

// TestResolveRefusesADotSegmentBeforeAnyToken: a client resolves `.` and `..`
// off the path, so neither may name an owner or a repository.
func TestResolveRefusesADotSegmentBeforeAnyToken(t *testing.T) {
	t.Parallel()
	for _, repo := range []string{"./app", "../app", "acme/.", "acme/..", ".//app", "/app", "acme/"} {
		auth, base, ref := forgejo.Resolve(env(), repo, "7")
		if ref == nil || ref.Code != forgejo.CodeBadTarget || auth.Stdin() != "" || base != "" {
			t.Errorf("%q = %v, config %q, base %q; want a bad-target refusal with no credential", repo, ref, auth.Stdin(), base)
		}
	}
}

// TestResolveRefusesLineBreak proves a token carrying a newline refuses before
// any curl argv or config can be built.
func TestResolveRefusesLineBreak(t *testing.T) {
	t.Parallel()
	e := env()
	e[forgejo.EnvToken] = "eval\ntoken"
	auth, base, ref := forgejo.Resolve(e, "acme/app", "7")
	if ref == nil || ref.Code != "auth-missing" {
		t.Fatalf("refusal = %v, want auth-missing", ref)
	}
	if want := "FORGEJO_TOKEN carries a line break — refusing to build a curl config"; ref.Message != want {
		t.Errorf("message = %q, want %q", ref.Message, want)
	}
	if auth.Stdin() != "" || base != "" {
		t.Errorf("refused Resolve returned config=%q base=%q", auth.Stdin(), base)
	}
}

// TestEndpoints pins every URL both verbs build, so the read and the write can
// never address different paths.
func TestEndpoints(t *testing.T) {
	t.Parallel()
	const base = "https://forgejo.invalid/api/v1/repos/acme/app/pulls/7"
	tests := []struct {
		name string
		got  string
		want string
	}{
		{name: "review list", got: forgejo.ReviewPageURL(base, 1), want: base + "/reviews?limit=50&page=1"},
		{name: "comments", got: forgejo.CommentsURL(base, "301"), want: base + "/reviews/301/comments"},
		{name: "user", got: forgejo.UserURL(base), want: "https://forgejo.invalid/api/v1/user"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.got != tc.want {
				t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
			}
		})
	}
}

// TestDecodeReviewList reads the review fields post depends on: the state that
// marks a draft, the commit the review covers, and the author login.
func TestDecodeReviewList(t *testing.T) {
	t.Parallel()
	raw := `[{"id":301,"state":"PENDING","body":"","commit_id":"aaaa",` +
		`"submitted_at":"2026-11-01T10:00:00Z","html_url":"https://forgejo.invalid/r/301",` +
		`"user":{"login":"rev"}}]`
	reviews, ok := forgejo.DecodeReviews(raw)
	if !ok {
		t.Fatal("DecodeReviews refused a valid page")
	}
	want := forgejo.Review{
		ID: 301, State: "PENDING", CommitID: "aaaa", SubmittedAt: "2026-11-01T10:00:00Z",
		HTMLURL: "https://forgejo.invalid/r/301", User: forgejo.User{Login: "rev"},
	}
	if len(reviews) != 1 || reviews[0] != want {
		t.Fatalf("reviews = %+v, want [%+v]", reviews, want)
	}
	if _, ok := forgejo.DecodeReviews("not json{"); ok {
		t.Error("DecodeReviews accepted a malformed page")
	}
}

// TestDecodeReviewAndUser pins the two single-object reads.
func TestDecodeReviewAndUser(t *testing.T) {
	t.Parallel()
	review, ok := forgejo.DecodeReview(`{"id":901,"state":"APPROVED","html_url":"u","submitted_at":"t"}`)
	if !ok || review.ID != 901 || review.State != "APPROVED" || review.HTMLURL != "u" || review.SubmittedAt != "t" {
		t.Fatalf("DecodeReview = %+v, %v", review, ok)
	}
	user, ok := forgejo.DecodeUser(`{"login":"rev"}`)
	if !ok || user.Login != "rev" {
		t.Fatalf("DecodeUser = %+v, %v", user, ok)
	}
}

// TestDecodePull pins the head read: the drift check compares this SHA against
// the bundle head.
func TestDecodePull(t *testing.T) {
	t.Parallel()
	pull := forgejo.DecodePull(`{"head":{"sha":"aaaa"},"base":{"sha":"bbbb"}}`)
	if pull.Head.SHA != "aaaa" {
		t.Errorf("head sha = %q, want aaaa", pull.Head.SHA)
	}
	if got := forgejo.DecodePull("not json{").Head.SHA; got != "" {
		t.Errorf("malformed pull head = %q, want the empty pull", got)
	}
}

// TestResolution pins the one resolution rule threads and the post recheck
// share: a comment with no resolver is an open thread, a null resolver is the
// same as a missing one, and a resolver that is not an object is no reading,
// which is never taken for resolved.
func TestResolution(t *testing.T) {
	t.Parallel()
	tests := []struct {
		comment                  map[string]any
		name                     string
		wantResolved, wantUnread bool
	}{
		{name: "no resolver", comment: map[string]any{"id": float64(1)}},
		{name: "null resolver", comment: map[string]any{"resolver": nil}},
		{name: "resolved", comment: map[string]any{"resolver": map[string]any{"login": "rev"}}, wantResolved: true},
		{name: "resolved by id", comment: map[string]any{"resolver": map[string]any{"id": float64(9)}}, wantResolved: true},
		{name: "empty resolver", comment: map[string]any{"resolver": map[string]any{}}, wantUnread: true},
		{name: "resolver with no user", comment: map[string]any{"resolver": map[string]any{"full_name": "Rev"}}, wantUnread: true},
		{name: "blank login", comment: map[string]any{"resolver": map[string]any{"login": ""}}, wantUnread: true},
		{name: "zero id", comment: map[string]any{"resolver": map[string]any{"id": float64(0)}}, wantUnread: true},
		{name: "string resolver", comment: map[string]any{"resolver": "rev"}, wantUnread: true},
		{name: "true resolver", comment: map[string]any{"resolver": true}, wantUnread: true},
		{name: "false resolver", comment: map[string]any{"resolver": false}, wantUnread: true},
		{name: "list resolver", comment: map[string]any{"resolver": []any{}}, wantUnread: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resolved, unreadable := forgejo.Resolution(tc.comment)
			if resolved != tc.wantResolved || unreadable != tc.wantUnread {
				t.Errorf("Resolution(%v) = %v, %v; want %v, %v", tc.comment, resolved, unreadable, tc.wantResolved, tc.wantUnread)
			}
		})
	}
}

// TestDecodeComments pins the comment page decode Resolution runs over.
func TestDecodeComments(t *testing.T) {
	t.Parallel()
	comments, ok := forgejo.DecodeComments(`[{"id":401,"position":2},{"id":402,"resolver":{"login":"rev"}}]`)
	if !ok || len(comments) != 2 {
		t.Fatalf("DecodeComments = %v, %v", comments, ok)
	}
	first, _ := forgejo.Resolution(comments[0])
	second, _ := forgejo.Resolution(comments[1])
	if first || !second {
		t.Errorf("resolution read = %v, %v; want false, true", first, second)
	}
	if _, ok := forgejo.DecodeComments(`{"id":401}`); ok {
		t.Error("DecodeComments accepted an object where the API sends an array")
	}
}
