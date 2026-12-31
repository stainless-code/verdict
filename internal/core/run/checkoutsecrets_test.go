package run

import (
	"path/filepath"
	"reflect"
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
	matches := func(expressions []string, path string) bool {
		return slices.ContainsFunc(expressions, func(e string) bool { return regexp.MustCompile("^" + e).MatchString(path) })
	}
	paths := []string{
		"envs/a.go", "my.env", "app/my.env", "server_pem", "prod.tfstate.env.example", "a/.env.example", ".ENV.SAMPLE",
		"key", "x.keys", "docs/id_rsa.md", "credentials.json.md", ".env.d/config", "sub/.Env", "tfstate",
	}
	for _, name := range secretFiles() {
		paths = append(paths, name, "deep/er/"+name, strings.ToUpper(name), name+"x", "x"+name)
	}
	for _, path := range paths {
		_, want := exclude.SecretRule(exclude.Secrets(), path, "")
		if got := matches(secret, path) && !matches(cleared, path); got != want {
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
		secrets: &checkoutSecrets{roots: []string{root}, states: []string{filepath.Join(root, ".verdict", "state")}, given: []string{filepath.Join(root, "ca.pem")}},
		state:   []statePath{{path: state}, {path: filepath.Join(root, "auth.json"), prefix: true}},
	}
	profile, err := seatbeltReviewProfile([]string{"/w/verdict-snapshot-1-2"}, filepath.Join(root, "tools", "bin", "pi"), box)
	if err != nil {
		t.Fatal(err)
	}
	if want := "/re\\\\.po/\\\\.[vV][eE][rR][dD][iI][cC][tT]/[sS][tT][aA][tT][eE](/|$)\"))"; !strings.Contains(profile, want) {
		t.Errorf("no denial of the review folders:\n%s", profile)
	}
	_, rule, found := strings.Cut(profile, "(deny file-read* (require-all (require-any (regex ")
	if !found || !strings.Contains(rule, "(allow file-read* file-write* (subpath \""+state) {
		t.Fatalf("no denial before the agent's own state:\n%s", profile)
	}
	rule, _, _ = strings.Cut(rule, "(deny file-write*")
	for _, kept := range []string{"/ca\\\\.pem(/|$)", "/tools(/|$)", "/home/\\\\.pi(/|$)", "/auth\\\\.json\"", "/re\\\\.po/[cC]"} {
		if !strings.Contains(rule, kept) {
			t.Errorf("the denial has no %s:\n%s", kept, rule)
		}
	}
}

func TestSecretFilesAreRankedByWhatTheChangeCannotChoose(t *testing.T) {
	t.Parallel()
	root := mustResolve(t, t.TempDir())
	for _, name := range []string{
		"node_modules/a/x.pem", "z/.env", "claimed/.env", "edited/.env", "old.pem", "new.pem", ".git/x.key",
		".verdict/state/42/x.key",
	} {
		writeUnder(t, root, filepath.FromSlash(name), "content of "+name+"\n")
	}
	names := strings.Fields("claimed/.env edited/.env old.pem new.pem")
	tracked := map[string]bool{}
	for _, name := range names[1:] {
		tracked[name] = true
	}
	c := &checkoutSecrets{
		roots: []string{root}, states: []string{filepath.Join(root, ".verdict", "state")},
		tracked: func(string) map[string]bool { return tracked },
		blobs: func(_ string, names []string) map[string]string {
			out := map[string]string{}
			for _, name := range names {
				out[name] = blobOf(t, root, name)
			}
			return out
		},
		// git hash-object names the content of new.pem so. The others are only named.
		change: changedBlobs("diff --git a/claimed/.env b/claimed/.env\nindex 1111111..2222222 100644\n" +
			"diff --git a/edited/.env b/edited/.env\nindex 1111111..3333333 100644\n" +
			"diff --git a/new.pem b/new.pem\nnew file mode 100644\nindex 0000000.." + blobOf(t, root, "new.pem")[:10] + "\n" +
			"--- /dev/null\n+++ b/new.pem\n@@ -0,0 +1 @@\n+index 1..9999999\n"),
	}
	got, err := c.files(func(string) bool { return false })
	want := [secretRanks][]string{
		secretUntracked: below(root, []string{"claimed/.env", "z/.env"}), secretInstalled: below(root, []string{"node_modules/a/x.pem"}),
		secretTracked: below(root, []string{"edited/.env", "old.pem"}), secretOfChange: below(root, []string{"new.pem"}),
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("files = %q, %v, want %q", got, err, want)
	}
}

func blobOf(t *testing.T, root, name string) string {
	t.Helper()
	return strings.TrimSpace(gitOut(t, root, "hash-object", "--", name))
}

func below(root string, lists ...[]string) []string {
	var out []string
	for _, rel := range slices.Concat(lists...) {
		out = append(out, filepath.Join(root, filepath.FromSlash(rel)))
	}
	return out
}

func TestSeatbeltRefusesACheckoutItCannotName(t *testing.T) {
	t.Parallel()
	long := "/" + strings.Repeat("folder/", 145)
	for name, secrets := range map[string]*checkoutSecrets{
		"checkout": {roots: []string{long}},
		"login":    {roots: []string{"/repo"}, given: []string{long + "x/ca.pem"}},
	} {
		profile, err := seatbeltReviewProfile([]string{"/w/verdict-snapshot-1-2"}, "", &reviewBox{secrets: secrets})
		if err == nil || !strings.Contains(err.Error(), "folder/folder") || !strings.Contains(err.Error(), "use a shorter path") {
			t.Errorf("%s: err = %v and a profile of %d bytes, want a refusal that names the path", name, err, len(profile))
		}
	}
}
