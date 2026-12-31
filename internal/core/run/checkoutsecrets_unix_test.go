//go:build darwin || linux

package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

// The agent waits for the host's part, then reports each file of $FILES that it
// can read by its absolute path. It fails at its end: an agent that exits 0
// without a review is started again, and would wait on the pipe forever.
const readsByPath = `#!/bin/sh
/bin/cat "$HOME/.pi/go.fifo" >/dev/null
echo STARTED
first="${FILES%%:*}"
(echo x > "${first%/*}/planted") 2>/dev/null && echo PLANTED
IFS=:
for f in $FILES; do
  if /bin/cat "$f" 2>/dev/null | /usr/bin/grep READABLE >/dev/null; then echo "READ $f"; fi
done
exit 7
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

func TestReviewSandboxHidesTheReviewFoldersOfTheCheckout(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	root := secretCheckout(t)
	linked := filepath.Join(root, "trees", "linked")
	gitOut(t, root, "worktree", "add", "-q", "--detach", linked)
	folders := []string{
		".verdict/state/42/full.raw.diff", ".verdict/state/41/inline.json", ".verdict/state/note.txt",
		"trees/linked/.verdict/state/7/incremental.diff",
	}
	for _, rel := range folders {
		writeUnder(t, root, filepath.FromSlash(rel), "READABLE\n")
	}
	shown := []string{".verdict/config.json", "src/main.go"}
	writeUnder(t, root, filepath.Join(".verdict", "config.json"), "READABLE\n")
	assertRead(t, readByPath(t, root, below(root, folders, shown), func() {}), below(root, shown))
}

// flood plants more secret files than the sandbox has room for on Linux, each
// in a folder where hiding it takes a mount of its own, and all of names that
// sort before .env. macOS denies by name and has no such room to run out of,
// which the same tests show there.
func flood(t *testing.T, root string) {
	t.Helper()
	for i := range 2800 {
		dir := fmt.Sprintf("-a/%04d/", i)
		for _, name := range []string{"0.pem", "b", "c"} {
			writeUnder(t, root, filepath.FromSlash(dir+name), "READABLE\n")
		}
	}
	for i := range 450 {
		writeUnder(t, root, fmt.Sprintf("-%d", i), "x")
	}
}

func TestReviewSandboxHidesYoursWhateverAChangeBrings(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	root := secretCheckout(t)
	exclude := filepath.Join(root, ".git", "info", "exclude")
	if err := os.WriteFile(exclude, []byte("/.verdict/\n.env*\n/deploy/\n/infra/\n/node_modules/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	flood(t, root)
	gitOut(t, root, "add", "-A")
	writeUnder(t, bundleDir(root), rawDiffFile, gitOut(t, root, "diff", "--cached", "HEAD"))
	gitOut(t, root, "commit", "-q", "-m", "flood")
	got := readByPath(t, root, below(root, hiddenInCheckout, shownInCheckout), func() {})
	assertRead(t, got, below(root, shownInCheckout))
}

func TestReviewSandboxRefusesToShowAFileOfYours(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("Seatbelt denies by name, however many there are")
	}
	requireReviewSandbox(t)
	root := secretCheckout(t)
	flood(t, root)
	_, ref, log := sandboxedRun(t, root, t.TempDir(), "#!/bin/sh\necho STARTED\n")
	if ref == nil || ref.Code != codeReviewSandboxUnavailable || strings.Contains(log, "STARTED") {
		t.Fatalf("refusal = %v, want the review not to start:\n%s", ref, log)
	}
	if hint := core.VerbRefusalHint("run", ref); !strings.Contains(hint, "fresh clone") {
		t.Errorf("hint = %q, want the safe way", hint)
	}
	for _, want := range []string{" secret file(s) that lie in the checkout", `that the change does not touch ("` + root + "/", "; nothing ran"} {
		if !strings.Contains(ref.Message, want) {
			t.Errorf("message = %q, want %q in it", ref.Message, want)
		}
	}
}

func TestReviewSandboxRefusesACheckoutItCannotLookThrough(t *testing.T) {
	t.Parallel()
	root := secretCheckout(t)
	walk := secretWalk{root: root, until: time.Now().Add(-time.Second), keep: func(string) bool { return false }}
	if err := filepath.WalkDir(root, walk.visit); err != nil || !walk.late || len(walk.found) != 0 {
		t.Errorf("a walk past its time: late = %t, found %q, %v", walk.late, walk.found, err)
	}
}

func TestWorktreesAreListedWithAnyPath(t *testing.T) {
	t.Parallel()
	root := mustResolve(t, confinedRoot(t))
	linked := filepath.Join(t.TempDir(), "linked\ntree")
	gitOut(t, root, "worktree", "add", "-q", "--detach", linked)
	st := &state{req: request(root, &capturedHost{})}
	got, err := st.worktrees(t.Context())
	if want := []string{root, contenttree.Resolved(linked)}; err != nil || !slices.Equal(resolvedPaths(got), want) {
		t.Errorf("worktrees = %q, %v, want %q", got, err, want)
	}
}

func TestSeatbeltDeniesAStateFolderThatIsALink(t *testing.T) {
	t.Parallel()
	base := mustResolve(t, t.TempDir())
	root, archive := filepath.Join(base, "linked"), filepath.Join(base, "archive")
	writeUnder(t, archive, "x", "")
	writeUnder(t, root, ".verdict/x", "")
	state := filepath.Join(root, ".verdict", "state")
	var b strings.Builder
	if err := errors.Join(os.Symlink(archive, state), (&checkoutSecrets{states: []string{state}}).seatbeltStates(&b)); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{archive + "/42/full.raw.diff", root + "/.verdict/state/42/full.raw.diff"} {
		if !deniedByRegex(t, b.String(), at) {
			t.Errorf("%s stays readable under\n%s", at, b.String())
		}
	}
	if deniedByRegex(t, b.String(), archive+"-other/x") {
		t.Errorf("a folder beside it is denied too:\n%s", b.String())
	}
}

func deniedByRegex(t *testing.T, profile, path string) bool {
	t.Helper()
	for _, literal := range regexp.MustCompile(`\(regex ("(?:[^"\\]|\\.)*")\)`).FindAllStringSubmatch(profile, -1) {
		expression, err := strconv.Unquote(literal[1])
		if err != nil {
			t.Fatal(err)
		}
		if regexp.MustCompile(expression).MatchString(path) {
			return true
		}
	}
	return false
}

// A file too big to read in time is yours, not the change's.
func TestTheTimeLimitCoversWhatGitReads(t *testing.T) {
	t.Parallel()
	root := mustResolve(t, confinedRoot(t))
	writeUnder(t, root, "new.pem", "content\n")
	st := &state{req: request(root, &capturedHost{})}
	late, soon := time.Now().Add(-time.Second), time.Now().Add(time.Minute)
	c := &checkoutSecrets{}
	st.reads(t.Context(), c)
	if got := c.blobs(late, root, []string{"new.pem"}); len(got) != 0 {
		t.Errorf("blobs = %v after the limit, want none", got)
	}
	if got := c.blobs(soon, root, []string{"new.pem"}); got["new.pem"] != blobOf(t, root, "new.pem") {
		t.Errorf("blobs = %v, want the file's", got)
	}
}
