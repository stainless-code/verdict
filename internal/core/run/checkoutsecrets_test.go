package run

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/exclude"
)

// macOS gets the rule as an expression, so it has to say what the rule says.
func TestSeatbeltSpellsTheSecretRule(t *testing.T) {
	t.Parallel()
	secret, cleared := secretRegexes(exclude.Secrets())
	deny, allow := regexp.MustCompile("^"+secret), regexp.MustCompile("^"+cleared)
	paths := []string{
		"envs/a.go", "my.env", "app/my.env", "server_pem", "prod.tfstate.env.example", "a/.env.example", ".ENV.SAMPLE",
		"key", "x.keys", "docs/id_rsa.md", "credentials.json.md", ".env.d/config", "sub/.Env", "tfstate",
	}
	for _, name := range secretFiles() {
		paths = append(paths, name, "deep/er/"+name, strings.ToUpper(name), name+"x", "x"+name)
	}
	for _, path := range paths {
		_, want := exclude.SecretRule(exclude.Secrets(), path, "")
		if got := deny.MatchString(path) && !allow.MatchString(path); got != want {
			t.Errorf("%s: the expression hides it = %t, the rule %t", path, got, want)
		}
	}
}

func TestSeatbeltHidesTheCheckoutsSecretFiles(t *testing.T) {
	t.Parallel()
	posixOnly(t)
	root := filepath.Join(mustResolve(t, t.TempDir()), "re.po")
	state := filepath.Join(root, "home", ".pi")
	box := &reviewBox{
		secrets: &checkoutSecrets{roots: []string{root}, given: []string{filepath.Join(root, "ca.pem")}},
		state:   []statePath{{path: state}, {path: filepath.Join(root, "auth.json"), prefix: true}},
	}
	profile, err := seatbeltReviewProfile([]string{"/w/verdict-snapshot-1-2"}, filepath.Join(root, "tools", "bin", "pi"), box)
	if err != nil {
		t.Fatal(err)
	}
	_, rule, found := strings.Cut(profile, "(deny file-read* (require-all (regex ")
	if !found || !strings.Contains(rule, "(allow file-read* file-write* (subpath \""+state) {
		t.Fatalf("no denial before the agent's own state:\n%s", profile)
	}
	rule, _, _ = strings.Cut(rule, "(deny file-write*")
	for _, kept := range []string{"/ca\\\\.pem(/|$)", "/tools(/|$)", "/home/\\\\.pi(/|$)", "/auth\\\\.json\"", "/re\\\\.po/("} {
		if !strings.Contains(rule, kept) {
			t.Errorf("the denial has no %s:\n%s", kept, rule)
		}
	}
}

func TestSecretsOfDependenciesAreHiddenLast(t *testing.T) {
	t.Parallel()
	root := mustResolve(t, t.TempDir())
	for _, name := range []string{"node_modules/a/x.pem", "z/.env", ".git/x.key"} {
		writeUnder(t, root, filepath.FromSlash(name), "x")
	}
	c := &checkoutSecrets{roots: []string{root}}
	got, _ := c.files(func(string) bool { return false })
	want := []string{filepath.Join(root, "z", ".env"), filepath.Join(root, "node_modules", "a", "x.pem")}
	if !slices.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
}
