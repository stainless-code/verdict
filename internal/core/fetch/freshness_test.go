package fetchcore

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func freshness(t *testing.T, bundle string) *core.RefusalError {
	t.Helper()
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return readcommon.CheckLocalFresh(t.Context(), coreexec.Runner{}, root, bundle)
}

func gitSteps(t *testing.T, git func(...string) (string, error), steps ...[]string) {
	t.Helper()
	for _, args := range steps {
		if out, err := git(args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// Every shape of text a scan writes must read back as the file it came from,
// or a review of an untouched file could never be recorded.
func TestScanIsFreshUntilAFileItReadChanges(t *testing.T) {
	git, app := scratchRepo(t)
	files := map[string]string{
		"plain.txt":        "one\ntwo\n",
		"no newline.txt":   "one\ntwo",
		"crlf.txt":         "one\r\ntwo\r\n",
		"caf\u00e9.txt":    "one\n",
		"empty.txt":        "",
		"looks like.patch": "diff --git a/x b/x\n@@ -1 +1 @@\n\\ No newline at end of file\n+++ b/x\n",
	}
	mustWrite(t, app, "committed\n")
	gitSteps(t, git, []string{"add", "."}, []string{"commit", "-qm", "one"})
	for name, body := range files {
		mustWrite(t, name, body)
	}
	mustWrite(t, "binary.bin", "a\x00b")
	bundle, err := fetchLocal(t, &LocalFlags{Scan: []string{"."}})
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, "unscanned.txt", "added after the scan\n")
	if ref := freshness(t, bundle); ref != nil {
		t.Fatalf("untouched files read as %s: %s", ref.Code, ref.Message)
	}
	for name, body := range files {
		requireStaleScan(t, bundle, name, body)
	}
	if err := os.Remove("plain.txt"); err != nil {
		t.Fatal(err)
	}
	if ref := freshness(t, bundle); ref == nil {
		t.Error("a deleted file still reads as fresh")
	}
}

func requireStaleScan(t *testing.T, bundle, name, body string) {
	t.Helper()
	mustWrite(t, name, body+"x")
	want := name + " no longer matches the fetched scan; review it again: verdict fetch-local o/r mine --scan ."
	if ref := freshness(t, bundle); ref == nil || ref.Code != "coverage-stale" || ref.Message != want {
		t.Errorf("after an edit: %v, want coverage-stale %q", ref, want)
	}
	mustWrite(t, name, body)
}

const (
	contentBase     = "one\n"
	contentReviewed = "reviewed\n"
	contentOther    = "nobody read this\n"
)

// Main refused any tracked diff over 4 MiB as changed, although nothing was.
func TestLargeUntouchedDiffIsFresh(t *testing.T) {
	git, app := scratchRepo(t)
	mustWrite(t, app, contentBase)
	mustWrite(t, "package-lock.json", "{}\n")
	gitSteps(t, git, []string{"add", "."}, []string{"commit", "-qm", "one"})
	mustWrite(t, app, contentReviewed)
	mustWrite(t, "package-lock.json", strings.Repeat("a line of a lock file that is longer than most\n", 5<<20/47))
	var human, diag bytes.Buffer
	var streamed []string
	req := worktreeReq(nil, &human, &diag, &streamed)
	req.Commander = coreexec.Runner{OutputCap: coreexec.FetchOutputCap}
	if _, err := RunLocal(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if ref := freshness(t, filepath.Join(".verdict", "state", "local-mine")); ref != nil {
		t.Errorf("nothing changed, and it reads as %s: %s", ref.Code, ref.Message)
	}
}

// Two fetches of the same edit over two bases show the same diff, and are two
// states: a receipt of one must not answer for the other.
func TestSameEditOverAnotherBaseIsAnotherState(t *testing.T) {
	git, app := scratchRepo(t)
	mustWrite(t, app, contentBase)
	mustWrite(t, "other.txt", "one\n")
	gitSteps(t, git, []string{"add", "."}, []string{"commit", "-qm", "one"}, []string{"branch", "elsewhere"})
	mustWrite(t, "other.txt", "two\n")
	gitSteps(t, git, []string{"commit", "-qam", "two"})
	mustWrite(t, app, contentReviewed)
	for _, scan := range [][]string{nil, {"app.txt"}} {
		gitSteps(t, git, []string{"switch", "-q", "main"})
		state, diff := fetchedState(t, scan)
		gitSteps(t, git, []string{"switch", "-q", "elsewhere"})
		if other, same := fetchedState(t, scan); other == state || same != diff {
			t.Errorf("scan %v: states %s and %s over diffs %s and %s, want two states over one diff", scan, state, other, diff, same)
		}
	}
}

func fetchedState(t *testing.T, scan []string) (state, diff string) {
	t.Helper()
	bundle, err := fetchLocal(t, &LocalFlags{Scan: scan})
	if err != nil {
		t.Fatal(err)
	}
	state = readcommon.OpenBundle(bundle).Reviewed()
	if !strings.HasPrefix(state, "state:") || len(state) != len("state:")+64 {
		t.Errorf("Reviewed() = %q, want state:<sha256>", state)
	}
	return state, sha256Hex(filepath.Join(bundle, "full.diff"))
}

func TestReplacedDiffNamesNoState(t *testing.T) {
	git, app := scratchRepo(t)
	mustWrite(t, app, contentBase)
	gitSteps(t, git, []string{"add", "."}, []string{"commit", "-qm", "one"})
	mustWrite(t, app, contentReviewed)
	bundle, err := fetchLocal(t, &LocalFlags{})
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(bundle, "full.diff"), "another diff\n")
	if got := readcommon.OpenBundle(bundle).Reviewed(); got != "" {
		t.Errorf("a replaced diff is still named %q", got)
	}
}
