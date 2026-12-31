//go:build unix

package verifycore

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/secretfiles"
)

// secretCheckout is a checkout with a file that git ignores, one that it
// tracks, a package's and a raw diff, and a second worktree with a file of its
// own. home is far from it.
func secretCheckout(t *testing.T) (checkout, linked string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(homeOutsideTmp(t)) // the sandbox hides /tmp as a whole
	mustSandboxFS(t, err)
	checkout, linked = filepath.Join(base, "repo"), filepath.Join(base, "linked")
	mustSandboxFS(t, os.MkdirAll(checkout, 0o755))
	writeSecret(t, checkout, ".gitignore", ".env\n")
	writeSecret(t, checkout, "server.pem", "tracked")
	runGit(t, checkout, "init", "-q")
	runGit(t, checkout, "add", ".")
	runGit(t, checkout, "-c", "user.email=s@example.com", "-c", "user.name=s", "-c", "commit.gpgsign=false", "commit", "-qm", "base")
	runGit(t, checkout, "worktree", "add", "-q", "--detach", linked)
	for _, path := range []string{".env", "node_modules/a/cert.pem", ".verdict/state/42/full.raw.diff"} {
		writeSecret(t, checkout, path, "secret")
	}
	writeSecret(t, linked, "app/.env", "secret")
	return checkout, linked
}

func writeSecret(t *testing.T, root, name, body string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	mustSandboxFS(t, os.MkdirAll(filepath.Dir(path), 0o755))
	mustSandboxFS(t, os.WriteFile(path, []byte(body), 0o600))
}

func secretsOf(t *testing.T, checkout string) *checkoutSecrets {
	t.Helper()
	found, err := secretfiles.Of(t.Context(), secretfiles.GitBy(coreexec.Runner{}, os.Environ()), checkout, "", "the command")
	if err != nil {
		t.Fatal(err)
	}
	return &checkoutSecrets{Checkout: found, tries: new(hostsandbox.Tries)}
}

// Both halves are plans, so each is checked on every unix. The eval
// verify-sandbox-secrets runs a real command under the one of its system.
func TestTheLinuxSandboxHidesTheCheckoutsSecrets(t *testing.T) {
	checkout, linked := secretCheckout(t)
	in := homeInputs(t.TempDir())
	lent := filepath.Join(checkout, "node_modules")
	in.checkout = &checkoutInputs{secrets: secretsOf(t, checkout), shared: &[]sharedDir{{rel: "node_modules", real: lent}}}
	argv, ref := bwrapArgv(gitRoot(t), in)
	if ref != nil {
		t.Fatal(ref)
	}
	for _, path := range []string{
		checkout + "/.env", checkout + "/server.pem", linked + "/app/.env", checkout + "/.verdict/state/42/full.raw.diff",
	} {
		if !hiddenBy(argv, path) {
			t.Errorf("%s stays readable:\n%s", path, strings.Join(argv, " "))
		}
	}
	if hiddenBy(argv, lent+"/a/cert.pem") {
		t.Error("verify.share lends node_modules, and a file in it is hidden")
	}
}

// hiddenBy reports whether the last mount at or above path takes it away.
func hiddenBy(argv []string, path string) bool {
	hidden := false
	for i, arg := range argv {
		switch {
		case arg == hostsandbox.Tmpfs && hostsandbox.Within(path, argv[i+1]):
			hidden = true
		case (arg == hostsandbox.ROBind || arg == "--ro-bind-try") && i > 0 && hostsandbox.Within(path, argv[i+2]):
			hidden = argv[i+1] == os.DevNull
		}
	}
	return hidden
}

func TestTheMacProfileHidesTheCheckoutsSecrets(t *testing.T) {
	checkout, linked := secretCheckout(t)
	lent := filepath.Join(checkout, "node_modules")
	profile, ref := sandboxExecProfile(&sandboxProfileInputs{
		root: "/copy", private: "/nonexistent-tmp/private", tmpBase: "/nonexistent-tmp",
		secrets: secretsOf(t, checkout), readable: []string{lent, "/copy"},
	})
	if ref != nil {
		t.Fatal(ref)
	}
	allowed := strings.LastIndex(profile, "(allow file-read* ")
	for _, root := range []string{checkout, linked} {
		if rule := secretRuleAt(t, profile, root); rule <= allowed {
			t.Errorf("no denial of the secret files of %s after the last allowance (%d, %d):\n%s", root, rule, allowed, profile)
		}
	}
	for _, want := range []string{"[sS][tT][aA][tT][eE](/|$)", "(require-not (regex "} {
		if !strings.Contains(profile, want) {
			t.Errorf("the profile does not say %q:\n%s", want, profile)
		}
	}
}

func secretRuleAt(t *testing.T, profile, root string) int {
	t.Helper()
	literal, ref := seatbeltLiteral("^" + hostsandbox.SeatbeltRegexQuote(root) + "/")
	if ref != nil {
		t.Fatal(ref)
	}
	return strings.Index(profile, "(deny file-read* (require-all (require-any (regex "+strings.TrimSuffix(literal, `"`))
}

// A file that git ignores must find room. A tracked one is in the command's own
// copy as well, so it is only named.
func TestOnlyIgnoredFilesWithoutRoomRefuse(t *testing.T) {
	t.Parallel()
	const root = "/repo"
	c := &checkoutSecrets{}
	ignored := []string{root + "/.env"}
	if ref := c.judgeLeft([]string{root + "/server.pem", root + "/node_modules/x.pem"}, ignored); ref != nil || len(c.left) != 2 {
		t.Errorf("tracked and installed: %v, named %q", ref, c.left)
	}
	ref := c.judgeLeft([]string{root + "/.env"}, ignored)
	if ref == nil || ref.Code != codeSandboxUnavailable || !slices.Contains(strings.Fields(ref.Message), `"/repo/.env"`) {
		t.Errorf("ignored: %v, want a refusal that names the file", ref)
	}
}

// An MCP server verifies many times in one process.
func TestVerifyLetsGoOfTheFilesItHides(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	checkout, _ := secretCheckout(t)
	st := &state{req: &Request{RepoRoot: checkout, Sandbox: true}}
	st.req.Environ = os.Environ()
	secrets, ref := st.checkoutSecrets(t.Context(), coreexec.Runner{})
	if ref != nil {
		t.Fatal(ref)
	}
	mustSandboxFS(t, secrets.tries.Hides([]string{filepath.Join(checkout, ".env")}))
	if held := openBelow(t, checkout); held == 0 {
		t.Fatal("no file is held, so this test shows nothing")
	}
	st.releaseSandbox(nil)
	if held := openBelow(t, checkout); held != 0 {
		t.Errorf("%d file(s) of the checkout stay open", held)
	}
}

func openBelow(t *testing.T, dir string) int {
	t.Helper()
	open, err := os.ReadDir("/proc/self/fd")
	mustSandboxFS(t, err)
	n := 0
	for _, fd := range open {
		if target, err := os.Readlink("/proc/self/fd/" + fd.Name()); err == nil && strings.HasPrefix(target, dir) {
			n++
		}
	}
	return n
}
