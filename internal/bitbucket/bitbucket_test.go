package bitbucket_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/bitbucket"
	"github.com/stainless-code/verdict/internal/curlauth"
)

// env is the resolved environment every case starts from.
func env() map[string]string {
	return map[string]string{bitbucket.EnvToken: "test-token"}
}

// TestResolve pins the credential config and the pull-scoped base: the two
// literals a read and a write must share, with no credential in the argv.
func TestResolve(t *testing.T) {
	t.Parallel()
	auth, base, ref := bitbucket.Resolve(env(), "acme/app", "7")
	if ref != nil {
		t.Fatalf("Resolve refusal: %s: %s", ref.Code, ref.Message)
	}
	if want := "header = \"Authorization: Bearer test-token\"\n"; auth.Stdin() != want {
		t.Errorf("config = %q, want %q", auth.Stdin(), want)
	}
	if want := "https://api.bitbucket.org/2.0/repositories/acme/app/pullrequests/7"; base != want {
		t.Errorf("base = %q, want %q", base, want)
	}
}

// TestResolveRefusesTraversal proves a pull number that tries to escape the
// pull-scoped base, and a repo that is not one workspace/slug pair, refuse
// before any URL is built.
func TestResolveRefusesTraversal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		repo, pr, want string
	}{
		{"acme/app", "7/../../user", `bitbucket needs a numeric pull-request number, got "7/../../user"`},
		{"acme/app", "0", `bitbucket needs a numeric pull-request number, got "0"`},
		{"acme/app", "-1", `bitbucket needs a numeric pull-request number, got "-1"`},
		{"acme/app", "seven", `bitbucket needs a numeric pull-request number, got "seven"`},
		{"acme", "7", `bitbucket needs a workspace/repo slug, got "acme"`},
		{"acme/a/b", "7", `bitbucket needs a workspace/repo slug, got "acme/a/b"`},
		{"/app", "7", `bitbucket needs a workspace/repo slug, got "/app"`},
		{"acme/", "7", `bitbucket needs a workspace/repo slug, got "acme/"`},
		{"", "7", `bitbucket needs a workspace/repo slug, got ""`},
		{"acme/../app", "7", `bitbucket needs a workspace/repo slug, got "acme/../app"`},
		{"acme/..", "7", `bitbucket needs a workspace/repo slug, got "acme/.."`},
		{"acme/.", "7", `bitbucket needs a workspace/repo slug, got "acme/."`},
		{"../user", "7", `bitbucket needs a workspace/repo slug, got "../user"`},
		{"./app", "7", `bitbucket needs a workspace/repo slug, got "./app"`},
	} {
		assertBadTarget(t, tc.repo, tc.pr, tc.want)
	}
}

// assertBadTarget pins one refused pull position: the bad-target code, the
// operator sentence, and no built base to follow.
func assertBadTarget(t *testing.T, repo, pr, want string) {
	t.Helper()
	_, base, ref := bitbucket.Resolve(env(), repo, pr)
	if ref == nil {
		t.Errorf("Resolve(%q, %q) built %q, want a refusal", repo, pr, base)
		return
	}
	if ref.Code != "bad-target" || ref.Message != want {
		t.Errorf("Resolve(%q, %q) refusal = %q: %q, want bad-target: %q", repo, pr, ref.Code, ref.Message, want)
	}
	if base != "" {
		t.Errorf("Resolve(%q, %q) refused but built base %q", repo, pr, base)
	}
}

// TestAuthTokenBeatsBasic proves the Bearer token wins when both shapes
// are set, matching the fetch gate verbatim.
func TestAuthTokenBeatsBasic(t *testing.T) {
	t.Parallel()
	e := map[string]string{
		bitbucket.EnvToken: "tok", bitbucket.EnvUsername: "u", bitbucket.EnvPassword: "p",
	}
	auth, _, ref := bitbucket.APIBase(e)
	if ref != nil {
		t.Fatalf("APIBase refusal: %s: %s", ref.Code, ref.Message)
	}
	if got := auth.Stdin(); !contains(got, "tok") {
		t.Errorf("config = %q, want the Bearer token to win", got)
	}
}

// TestAuthBasic proves the user and password pair travels as curl's
// quoted `user` directive.
func TestAuthBasic(t *testing.T) {
	t.Parallel()
	e := map[string]string{bitbucket.EnvUsername: "u", bitbucket.EnvPassword: "p"}
	auth, _, ref := bitbucket.APIBase(e)
	if ref != nil {
		t.Fatalf("APIBase refusal: %s: %s", ref.Code, ref.Message)
	}
	if want := "user = \"u:p\"\n"; auth.Stdin() != want {
		t.Errorf("config = %q, want %q", auth.Stdin(), want)
	}
}

// TestAuthGatesTheEnvironment proves a missing credential refuses with
// the published code and names the variables, before any URL is built.
func TestAuthGatesTheEnvironment(t *testing.T) {
	t.Parallel()
	for _, e := range []map[string]string{
		{},
		{bitbucket.EnvUsername: "u"},
	} {
		assertAuthMissing(t, e)
	}
}

// assertAuthMissing pins one refused credential gate.
func assertAuthMissing(t *testing.T, e map[string]string) {
	t.Helper()
	auth, base, ref := bitbucket.APIBase(e)
	if ref == nil {
		t.Fatal("APIBase accepted an environment without a credential")
	}
	if ref.Code != "auth-missing" {
		t.Errorf("code = %q, want auth-missing", ref.Code)
	}
	sentence := "bitbucket needs BITBUCKET_TOKEN (Bearer) or BITBUCKET_USERNAME+BITBUCKET_PASSWORD"
	if ref.Message != sentence {
		t.Errorf("message = %q, want %q", ref.Message, sentence)
	}
	if auth.Stdin() != "" || base != "" {
		t.Errorf("refused APIBase returned config=%q base=%q", auth.Stdin(), base)
	}
}

// TestAuthRefusesLineBreak proves a credential carrying CR or LF refuses
// before any curl spawn.
func TestAuthRefusesLineBreak(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{bitbucket.EnvToken: "tok\nen"}, "BITBUCKET_TOKEN carries a line break — refusing to build a curl config"},
		{map[string]string{bitbucket.EnvUsername: "user", bitbucket.EnvPassword: "pa\rss"}, "BITBUCKET_USERNAME/BITBUCKET_PASSWORD carry a line break — refusing to build a curl config"},
	} {
		assertBitbucketLineBreak(t, tc.env, tc.want)
	}
}

// assertBitbucketLineBreak pins one refused credential gate.
func assertBitbucketLineBreak(t *testing.T, env map[string]string, want string) {
	t.Helper()
	auth, _, ref := bitbucket.APIBase(env)
	if ref == nil || ref.Code != "auth-missing" {
		t.Fatalf("refusal = %v, want auth-missing", ref)
	}
	if ref.Message != want {
		t.Errorf("message = %q, want %q", ref.Message, want)
	}
	if auth.Stdin() != "" {
		t.Errorf("refused auth built a config: %q", auth.Stdin())
	}
}

// TestDecodePull pins the head read: the source commit hash is the live
// head the drift check compares.
func TestDecodePull(t *testing.T) {
	t.Parallel()
	pull := bitbucket.DecodePull(`{"source":{"commit":{"hash":"abc123"}},"links":{"html":{"href":"https://bitbucket.org/a/b/pr/7"}}}`)
	if got := pull.Source.Commit.Hash; got != "abc123" {
		t.Errorf("head = %q, want abc123", got)
	}
	if got := bitbucket.DecodePullHTML(`{"links":{"html":{"href":"https://bitbucket.org/a/b/pr/7"}}}`); got != "https://bitbucket.org/a/b/pr/7" {
		t.Errorf("html = %q, want the PR page", got)
	}
	if got := bitbucket.DecodePull("not json").Source.Commit.Hash; got != "" {
		t.Errorf("garbage head = %q, want empty", got)
	}
}

// TestDecodeUser pins the nickname precedence: nickname wins over the
// other spellings the host publishes.
func TestDecodeUser(t *testing.T) {
	t.Parallel()
	user, ok := bitbucket.DecodeUser(`{"nickname":"ana","username":"ana2","display_name":"Ana"}`)
	if !ok || user.Login() != "ana" {
		t.Errorf("login = %q, want ana", user.Login())
	}
	user, ok = bitbucket.DecodeUser(`{"username":"ana2"}`)
	if !ok || user.Login() != "ana2" {
		t.Errorf("login = %q, want ana2", user.Login())
	}
	if _, ok := bitbucket.DecodeUser("not json"); ok {
		t.Error("garbage user decoded")
	}
}

// TestDecodePage pins the page shape: values carries the rows, and a page
// without them, or one naming an unreadable next, is not a page.
func TestDecodePage(t *testing.T) {
	t.Parallel()
	rows, next, ok := bitbucket.DecodePage(`{"values":[{"id":1,"content":{"raw":"first"}}],"next":null}`)
	if !ok || next != "" || len(rows) != 1 || bitbucket.CommentBody(rows[0]) != "first" {
		t.Fatalf("rows = %v, next = %q, ok = %v", rows, next, ok)
	}
	if _, next, ok := bitbucket.DecodePage(`{"values":[],"next":"https://x/2"}`); !ok || next != "https://x/2" {
		t.Errorf("next = %q, ok = %v", next, ok)
	}
}

func TestDecodePageRefuses(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		``, `[]`, `{}`, `{"values":null}`, `{"values":{}}`, `{"values":[null]}`, `{"values":[{"id":1},7]}`,
		`{"values":[],"next":7}`, `{"values":[],"next":""}`, `{"values":[],"next":false}`, `{"values":[],"next":{}}`,
	} {
		if rows, _, ok := bitbucket.DecodePage(raw); ok {
			t.Errorf("%q decoded as the page %v", raw, rows)
		}
	}
}

func TestResolution(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		value      any
		resolved   bool
		unreadable bool
	}{
		{value: nil},
		{value: map[string]any{"type": "comment_resolution"}, resolved: true},
		{value: map[string]any{}, unreadable: true},
		{value: map[string]any{"user": map[string]any{}}, unreadable: true},
		{value: map[string]any{"type": ""}, unreadable: true},
		{value: map[string]any{"type": 7.0}, unreadable: true},
		{value: false, unreadable: true},
		{value: "resolved", unreadable: true},
		{value: []any{}, unreadable: true},
		{value: 1.0, unreadable: true},
	} {
		resolved, unreadable := bitbucket.Resolution(map[string]any{"resolution": tc.value})
		if resolved != tc.resolved || unreadable != tc.unreadable {
			t.Errorf("Resolution(%v) = %v, %v", tc.value, resolved, unreadable)
		}
	}
}

// headHashCase is one abbreviated-head read: what the host answered and the
// full hash that may come out of it.
type headHashCase struct {
	name, hash, answer, want string
	fail                     bool
}

// TestHeadHash pins that an abbreviated head is resolved or unknown, and never
// matched by prefix against anything the commit read did not answer whole.
func TestHeadHash(t *testing.T) {
	t.Parallel()
	const short = "0123456789ab"
	whole := short + strings.Repeat("c", 28)
	for _, tc := range []headHashCase{
		{name: "already whole", hash: whole, want: whole},
		{name: "resolved", hash: short, answer: `{"hash":"` + whole + `"}`, want: whole},
		{name: "another commit", hash: short, answer: `{"hash":"` + strings.Repeat("d", 40) + `"}`},
		{name: "still short", hash: short, answer: `{"hash":"` + short + `"}`},
		{name: "not hex", hash: short, answer: `{"hash":"` + short + strings.Repeat("z", 28) + `"}`},
		{name: "no hash", hash: short, answer: `{}`},
		{name: "not json", hash: short, answer: `nope`},
		{name: "failed read", hash: short, answer: `{"hash":"` + whole + `"}`, fail: true},
		{name: "no head", hash: "", answer: `{"hash":"` + whole + `"}`},
		{name: "too short", hash: "012345", answer: `{"hash":"` + whole + `"}`},
		{name: "path in head", hash: "../../user", answer: `{"hash":"` + whole + `"}`},
	} {
		checkHeadHash(t, short, tc)
	}
}

// checkHeadHash runs one case and holds every commit read to the one URL the
// short hash may reach.
func checkHeadHash(t *testing.T, short string, tc headHashCase) {
	t.Helper()
	const base = "https://api.bitbucket.org/2.0/repositories/o/r/pullrequests/7"
	var asked []string
	got, err := bitbucket.HeadHash(base, tc.hash, func(url string) (string, error) {
		asked = append(asked, url)
		if tc.fail {
			return tc.answer, errors.New("curl: (22) 404")
		}
		return tc.answer, nil
	})
	if got != tc.want || (err == nil) != (tc.want != "") {
		t.Errorf("%s: %q, %v", tc.name, got, err)
	}
	for _, url := range asked {
		if url != "https://api.bitbucket.org/2.0/repositories/o/r/commit/"+short {
			t.Errorf("%s: asked %s", tc.name, url)
		}
	}
}

// TestRepoBase pins that the pull segment is the last one, so a repository
// that is itself named pullrequests keeps its own path.
func TestRepoBase(t *testing.T) {
	t.Parallel()
	const root = "https://api.bitbucket.org/2.0/repositories/"
	for base, want := range map[string]string{
		root + "acme/app/pullrequests/7":                                root + "acme/app",
		root + "pullrequests/pullrequests/pullrequests/7":               root + "pullrequests/pullrequests",
		root + "acme/pullrequests/pullrequests/7":                       root + "acme/pullrequests",
		root + "pullrequests/app/pullrequests/7":                        root + "pullrequests/app",
		"https://api.bitbucket.org/2.0/repositories/acme/app/no/pulls/": "https://api.bitbucket.org/2.0/repositories/acme/app/no/pulls/",
	} {
		if got := bitbucket.RepoBase(base); got != want {
			t.Errorf("RepoBase(%q) = %q, want %q", base, got, want)
		}
	}
}

func TestThreadID(t *testing.T) {
	t.Parallel()
	if n, ok := bitbucket.ThreadID("42"); !ok || n != 42 {
		t.Errorf("ThreadID(42) = %d, %v", n, ok)
	}
	for _, id := range []string{"", "0", "-1", "+1", "007", "1/resolve", "../1", "1?x=1", "abc", "1.0"} {
		if _, ok := bitbucket.ThreadID(id); ok {
			t.Errorf("ThreadID(%q) accepted", id)
		}
	}
}

// TestCommentHelpers pins the row reads the duplicate check uses.
func TestCommentHelpers(t *testing.T) {
	t.Parallel()
	row := map[string]any{
		"id": float64(42), "content": map[string]any{"raw": "hi"},
		"user": map[string]any{"nickname": "ana"}, "inline": map[string]any{"path": "a.go", "to": float64(2)},
	}
	if !bitbucket.IsInline(row) || bitbucket.CommentBody(row) != "hi" ||
		bitbucket.CommentAuthor(row) != "ana" || bitbucket.CommentID(row) != "42" {
		t.Errorf("row helpers = inline %v body %q author %q id %q", bitbucket.IsInline(row),
			bitbucket.CommentBody(row), bitbucket.CommentAuthor(row), bitbucket.CommentID(row))
	}
	plain := map[string]any{"id": "7"}
	if bitbucket.IsInline(plain) {
		t.Error("a row without inline read as inline")
	}
}

// TestSameOrigin pins the next-URL gate: same-origin follows, foreign
// refuses.
func TestSameOrigin(t *testing.T) {
	t.Parallel()
	base := "https://api.bitbucket.org/2.0/repositories/acme/app/pullrequests/7"
	next := base + "/comments?pagelen=100&cursor=2"
	if !bitbucket.SameOrigin(base, next) {
		t.Error("same-origin next refused")
	}
	if bitbucket.SameOrigin(base, "https://evil.invalid/comments") {
		t.Error("foreign next followed")
	}
	if bitbucket.SameOrigin(base, "") {
		t.Error("empty next followed")
	}
}

// TestCredentialNeverOnArgv proves the token stays in the curl config
// stdin, not in the spawned argv.
func TestCredentialNeverOnArgv(t *testing.T) {
	t.Parallel()
	auth, _, ref := bitbucket.APIBase(env())
	if ref != nil {
		t.Fatalf("APIBase refusal: %v", ref)
	}
	argv, stdin := auth.StdinArgv("-sf", "https://api.bitbucket.org/2.0/repositories/acme/app/pullrequests/7")
	if want := []string{"--config", "-", "-sf", "https://api.bitbucket.org/2.0/repositories/acme/app/pullrequests/7"}; !equal(argv, want) {
		t.Errorf("argv = %q, want %q", argv, want)
	}
	if want := "header = \"Authorization: Bearer test-token\"\n"; stdin != want {
		t.Errorf("stdin = %q, want %q", stdin, want)
	}
	if _, ok := any(auth).(curlauth.Credential); !ok {
		t.Error("auth is not a curl credential")
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
