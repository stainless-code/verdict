//go:build darwin || linux

package run

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

// The agent waits for the host's part, then reports each file of $FILES that it
// can read by its absolute path.
const readsByPath = `#!/bin/sh
/bin/cat "$HOME/.pi/go.fifo" >/dev/null
echo STARTED
first="${FILES%%:*}"
(echo x > "${first%/*}/planted") 2>/dev/null && echo PLANTED
IFS=:
for f in $FILES; do
  if /bin/cat "$f" 2>/dev/null | /usr/bin/grep READABLE >/dev/null; then echo "READ $f"; fi
done
`

var (
	hiddenInCheckout = []string{
		".env", "apps/web/.env.local", "deploy/Server.PEM", "infra/prod.tfstate", "node_modules/dep/test.key",
	}
	shownInCheckout = []string{
		".env.example", "apps/web/index.ts", "deploy/readme.md", "node_modules/dep/index.js", "src/main.go",
	}
)

// secretCheckout is a checkout outside the folders that the sandbox hides
// whole, with secret files that git does not track.
func secretCheckout(t *testing.T) string {
	t.Helper()
	root := filepath.Join(mustResolve(t, visibleTempDir(t)), "repo")
	if err := os.CopyFS(root, os.DirFS(fixtureRoot(t))); err != nil {
		t.Fatal(err)
	}
	testenv.Checkout(t, root)
	plantCheckout(t, root)
	return root
}

func plantCheckout(t *testing.T, root string) {
	t.Helper()
	for _, rel := range slices.Concat(hiddenInCheckout, shownInCheckout) {
		writeUnder(t, root, filepath.FromSlash(rel), "READABLE\n")
	}
}

func below(root string, lists ...[]string) []string {
	var out []string
	for _, rel := range slices.Concat(lists...) {
		out = append(out, filepath.Join(root, filepath.FromSlash(rel)))
	}
	return out
}

// readByPath runs a review of root whose agent tries files, once the host has
// done during while the agent was up.
func readByPath(t *testing.T, root string, files []string, during func(), env ...string) []string {
	t.Helper()
	return readByPathAt(t, t.TempDir(), root, files, during, env...)
}

func readByPathAt(t *testing.T, home, root string, files []string, during func(), env ...string) []string {
	t.Helper()
	fifo := filepath.Join(home, ".pi", "go.fifo")
	makeFIFO(t, fifo)
	done := make(chan string, 1)
	go func() {
		_, ref, log := sandboxedRun(t, root, home, readsByPath, append(env, "FILES="+strings.Join(files, ":"))...)
		if ref != nil {
			log += "\nrefused: " + ref.Message
		}
		done <- log
	}()
	w := openFIFOWriter(t, fifo, done)
	during()
	_ = w.Close()
	log := <-done
	if !strings.Contains(log, "STARTED") || strings.Contains(log, "PLANTED") {
		t.Fatalf("the agent did not run, or wrote into the checkout's folder:\n%s", log)
	}
	var read []string
	for line := range strings.Lines(log) {
		if file, ok := strings.CutPrefix(strings.TrimSpace(line), "READ "); ok {
			read = append(read, file)
		}
	}
	return read
}

func assertRead(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("by absolute path the agent reads\n%q, want\n%q", got, want)
	}
}

func TestReviewSandboxHidesTheCheckoutsSecretFiles(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	root := secretCheckout(t)
	got := readByPath(t, root, below(root, hiddenInCheckout, shownInCheckout), func() {})
	assertRead(t, got, below(root, shownInCheckout))
}

func TestReviewSandboxHidesASecretFileThatChangesDuringTheRun(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	root := secretCheckout(t)
	during := func() {
		writeUnder(t, root, ".env.new", "READABLE\n")
		if err := os.Rename(filepath.Join(root, ".env.new"), filepath.Join(root, ".env")); err != nil {
			t.Error(err)
		}
		writeUnder(t, root, ".env.production", "READABLE\n")
	}
	got := readByPath(t, root, below(root, []string{".env", ".env.production"}, shownInCheckout), during)
	assertRead(t, got, below(root, shownInCheckout))
}

func TestReviewSandboxHidesTheSecretFilesOfEveryWorktree(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	root := secretCheckout(t)
	linked := filepath.Join(filepath.Dir(root), "linked")
	gitOut(t, root, "worktree", "add", "-q", "--detach", linked)
	plantCheckout(t, linked)
	if err := os.CopyFS(filepath.Join(linked, ".verdict", "state"), os.DirFS(filepath.Join(root, ".verdict", "state"))); err != nil {
		t.Fatal(err)
	}
	files := append(below(root, hiddenInCheckout, shownInCheckout), below(linked, hiddenInCheckout, shownInCheckout)...)
	want := append(below(root, shownInCheckout), below(linked, shownInCheckout)...)
	assertRead(t, readByPath(t, root, files, func() {}), want)
	assertRead(t, readByPath(t, linked, files, func() {}), want)
}

// What the agent connects with stays. A variable that names another file, or
// the checkout itself, opens nothing.
func TestReviewSandboxShowsTheSecretFilesThatTheAgentIsGiven(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	root := secretCheckout(t)
	given := filepath.Join(root, "deploy", "Server.PEM")
	got := readByPath(t, root, below(root, hiddenInCheckout), func() {}, "NODE_EXTRA_CA_CERTS="+given,
		"SSL_CERT_FILE="+root, "PWD="+root, "DIRENV_FILE="+filepath.Join(root, ".env"))
	assertRead(t, got, []string{given})
}

func TestReviewSandboxHidesWhatASecretLinkLeadsTo(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("Seatbelt judges the file that a link leads to by its own name")
	}
	requireReviewSandbox(t)
	root := secretCheckout(t)
	target := filepath.Join(filepath.Dir(root), "shared-settings")
	writeUnder(t, filepath.Dir(root), "shared-settings", "READABLE\n")
	link := filepath.Join(root, "apps", ".env")
	mustSymlink(t, target, link)
	assertRead(t, readByPath(t, root, []string{link, target}, func() {}), nil)
}

// A home that is a repository, as with dotfiles: the sandbox rebuilds it for
// the credentials, and the agent's own folder is in the checkout.
func TestReviewSandboxHidesTheSecretFilesOfAHomeUnderGit(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	root := secretCheckout(t)
	own := filepath.Join(root, ".pi", "agent", "own.key")
	writeUnder(t, root, filepath.Join(".pi", "agent", "own.key"), "READABLE\n")
	// The credential table hides ~/.env and every name that starts with it.
	shown := append(below(root, shownInCheckout[1:]), own)
	writeUnder(t, root, filepath.Join(".ssh", "id_rsa"), "READABLE\n")
	tried := slices.Concat(below(root, hiddenInCheckout, []string{".ssh/id_rsa"}), shown)
	assertRead(t, readByPathAt(t, root, root, tried, func() {}), shown)
}

func TestReviewSandboxNamesTheSecretFilesItCannotHide(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("Seatbelt denies them all by name")
	}
	requireReviewSandbox(t)
	root := secretCheckout(t)
	for i := range 905 {
		writeUnder(t, root, fmt.Sprintf("node_modules/keys/%03d.pem", i), "x")
	}
	script := "#!/bin/sh\nprintf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"
	resp, ref, log := sandboxedRun(t, root, t.TempDir(), script)
	if ref != nil {
		t.Fatalf("refused: %v\n%s", ref, log)
	}
	assertWarned(t, resp.Warnings, "more secret files than the review sandbox can hide: an agent can read 5 of them by "+
		"their absolute path: "+root+"/node_modules/")
}
