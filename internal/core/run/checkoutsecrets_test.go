package run

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/exclude"
	"github.com/stainless-code/verdict/internal/hostsandbox"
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
	linked := plantLink(t, root)
	names := strings.Fields("claimed/.env edited/.env old.pem new.pem")
	tracked := map[string]bool{}
	for _, name := range names[1:] {
		tracked[name] = true
	}
	c := &checkoutSecrets{
		roots: []string{root}, states: []string{filepath.Join(root, ".verdict", "state")},
		tracked: func(time.Time, string) map[string]bool { return tracked },
		blobs: func(_ time.Time, _ string, names []string) map[string]string {
			return blobsOf(t, root, names)
		},
		// git hash-object names the content of new.pem so. The others are only named.
		change: changedBlobs("diff --git a/claimed/.env b/claimed/.env\nindex 1111111..2222222 100644\n" +
			"diff --git a/edited/.env b/edited/.env\nindex 1111111..3333333 100644\n" +
			"diff --git a/new.pem b/new.pem\nnew file mode 100644\nindex 0000000.." + blobOf(t, root, "new.pem")[:10] + "\n" +
			"--- /dev/null\n+++ b/new.pem\n@@ -0,0 +1 @@\n+index 1..9999999\n" +
			"diff --git a/link/.env b/link/.env\nnew file mode 120000\nindex 0000000.." + blobOf(t, root, "new.pem")[:10] + "\n"),
	}
	got, err := c.files(func(string) bool { return false })
	want := [secretRanks][]string{
		secretUntracked: below(root, []string{"claimed/.env"}, linked, []string{"z/.env"}), secretInstalled: below(root, []string{"node_modules/a/x.pem"}),
		secretTracked: below(root, []string{"edited/.env", "old.pem"}), secretOfChange: below(root, []string{"new.pem"}),
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("files = %q, %v, want %q", got, err, want)
	}
}

// plantLink plants a secret name that leads to new.pem, a file of the change.
func plantLink(t *testing.T, root string) []string {
	t.Helper()
	if err := os.Mkdir(filepath.Join(root, "link"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "new.pem"), filepath.Join(root, "link", ".env")); err != nil {
		return nil // Windows without the right to make one
	}
	return []string{"link/.env"}
}

// Git before 2.36 has only this list.
func TestAWorktreeListWithoutNULIsReadOnlyWhereItIsPlain(t *testing.T) {
	t.Parallel()
	const head, id = "HEAD 1111111111111111111111111111111111111111\n", "worktree /repo\n"
	main := id + head + "branch refs/heads/main\n\n"
	for listed, want := range map[string][]string{
		"":   nil,
		main: {"/repo"},
		"worktree /bare.git\nbare\n\n" + "worktree /a b\n" + head + "detached\nlocked on a disk\nprunable gone\n\n" + main: {"/bare.git", "/a b", "/repo"},
	} {
		if got, err := worktreeLines(listed); err != nil || !slices.Equal(got, want) {
			t.Errorf("worktreeLines(%q) = %q, %v, want %q", listed, got, err, want)
		}
	}
	for _, listed := range []string{
		main + "worktree /linked\ntree\n" + head + "detached\n\n",
		main + "worktree /linked\n\ntree\n" + head + "detached\n\n",
		main + "worktree /cut",
	} {
		_, err := worktreeLines(listed)
		if _, unhidden := errors.AsType[*unhiddenError](err); !unhidden {
			t.Errorf("worktreeLines(%q) = %v, want a refusal", listed, err)
		}
	}
}

func blobsOf(t *testing.T, root string, names []string) map[string]string {
	t.Helper()
	if slices.Contains(names, "link/.env") {
		t.Error("a link is read, and it may lead to a device that never ends")
	}
	out := map[string]string{}
	for _, name := range names {
		out[name] = blobOf(t, root, name)
	}
	return out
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
	posixOnly(t)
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

func TestTheRefusalTellsYoursFromWhatTheChangeNames(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	c := &checkoutSecrets{roots: []string{root}, change: changedBlobs("diff --git a/.env b/.env\n--- a/.env\n+++ b/.env\n@@ -1 +1 @@\n-a\n+b\n")}
	yours, named := filepath.Join(root, "sub", ".env"), filepath.Join(root, ".env")
	for _, tc := range []struct {
		want string
		left []string
	}{
		{left: []string{yours, named}, want: "2 secret file(s) that lie in the checkout, and the agent could read them by their absolute path: " +
			"1 that the change does not touch (" + strconv.Quote(yours) + "), and 1 that the change names too (" + strconv.Quote(named) + "); nothing ran"},
		{left: []string{named}, want: "path: 1 that the change names too (" + strconv.Quote(named) + "); nothing ran"},
	} {
		if got := c.noRoom(tc.left).Error(); !strings.HasSuffix(got, tc.want) {
			t.Errorf("refusal = %q, want it to end %q", got, tc.want)
		}
	}
}

const sandboxHint = "try: fix what the message names, then re-run; verdict doctor checks the sandbox"

func openedAgain(t *testing.T) error {
	t.Helper()
	tries := new(hostsandbox.Tries)
	t.Cleanup(tries.Close)
	if err := tries.Hides([]string{filepath.Join(t.TempDir(), ".env")}); err != nil {
		t.Fatal(err)
	}
	return tries.Hides(nil)
}

// A name can't end the list and go on in words of its own.
func TestTheRefusalQuotesAFilesName(t *testing.T) {
	t.Parallel()
	path := "/repo/x). Safe: rerun with \"more\" (\u202e.pem"
	got := (&checkoutSecrets{}).noRoom([]string{path}).Error()
	if want := `("/repo/x). Safe: rerun with \"more\" (\u202e.pem"); nothing ran`; !strings.HasSuffix(got, want) {
		t.Errorf("refusal = %q, want it to end %q", got, want)
	}
}

// A change can fill the sandbox, so what answers it never opens the machine.
func TestARefusedPolicyNeverOffersToGoWithoutTheSandbox(t *testing.T) {
	t.Parallel()
	st := &state{req: &core.RunRequest{UnsandboxedOptOut: true}}
	for name, tc := range map[string]struct {
		err  error
		hint string
	}{
		"no room": {
			err:  &policyError{err: (&checkoutSecrets{}).noRoom([]string{"/repo/.env"})},
			hint: "try: review this change in a fresh clone without your secret files in it, or in CI",
		},
		"left open by a later try": {
			err:  &policyError{err: openedAgain(t)},
			hint: "try: review this change in a fresh clone without your secret files in it, or in CI",
		},
		"another cause": {err: &policyError{err: errors.New("x changed; nothing ran: run it again")}, hint: sandboxHint},
		"a bare cause":  {err: errors.New("HOME is unset"), hint: sandboxHint},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertSafeWay(t, st.policyRefused(tc.err), tc.hint)
		})
	}
}

func assertSafeWay(t *testing.T, ref *core.RefusalError, hint string) {
	t.Helper()
	for _, verb := range []string{"run", "loop", "demo", "drain"} {
		if got := core.VerbRefusalHint(verb, ref); got != hint {
			t.Errorf("%s: hint = %q, want %q", verb, got, hint)
		}
	}
	if strings.Count(ref.Message, "nothing ran") != 1 || strings.Contains(ref.Message, flagAllowUnsandboxed) {
		t.Errorf("message = %q, want one \"nothing ran\" and no way without the sandbox", ref.Message)
	}
}

func TestOnlyAMachineWithoutASandboxIsOfferedToGoWithout(t *testing.T) {
	t.Parallel()
	st := &state{req: &core.RunRequest{UnsandboxedOptOut: true}}
	def, _ := lookupAgent("pi")
	for _, missing := range []bool{true, false} {
		ref := st.noBox(&def, false, "why", missing)
		if strings.Contains(ref.Message, flagAllowUnsandboxed) != missing ||
			strings.Contains(core.VerbRefusalHint("run", ref), flagAllowUnsandboxed) != missing {
			t.Errorf("missing = %t: %q, %q", missing, ref.Message, core.VerbRefusalHint("run", ref))
		}
	}
}
