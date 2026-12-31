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
	"github.com/stainless-code/verdict/internal/testkit"
)

func (in checkout) freshness(t *testing.T, bundle string) *core.RefusalError {
	t.Helper()
	return readcommon.CheckLocalFresh(t.Context(), coreexec.Runner{}, in.dir, bundle)
}

// Every shape of text a scan writes must read back as the file it came from,
// or a review of an untouched file could never be recorded.
func TestScanIsFreshUntilAFileItReadChanges(t *testing.T) {
	in, app := newCheckout(t)
	t.Chdir(in.dir) // --scan is read where it is typed
	files := map[string]string{
		"plain.txt":        "one\ntwo\n",
		"no newline.txt":   "one\ntwo",
		"crlf.txt":         "one\r\ntwo\r\n",
		"caf\u00e9.txt":    "one\n",
		"empty.txt":        "",
		"looks like.patch": "diff --git a/x b/x\n@@ -1 +1 @@\n\\ No newline at end of file\n+++ b/x\n",
	}
	in.write(t, app, "committed\n")
	in.steps(t, []string{"add", "."}, []string{"commit", "-qm", "one"})
	for name, body := range files {
		in.write(t, name, body)
	}
	in.write(t, "binary.bin", "a\x00b")
	bundle, err := in.fetchLocal(t, &LocalFlags{Scan: []string{"."}})
	if err != nil {
		t.Fatal(err)
	}
	in.write(t, "unscanned.txt", "added after the scan\n")
	if ref := in.freshness(t, bundle); ref != nil {
		t.Fatalf("untouched files read as %s: %s", ref.Code, ref.Message)
	}
	for name, body := range files {
		in.requireStaleScan(t, bundle, name, body)
	}
	if err := os.Remove(in.at("plain.txt")); err != nil {
		t.Fatal(err)
	}
	if ref := in.freshness(t, bundle); ref == nil {
		t.Error("a deleted file still reads as fresh")
	}
}

func (in checkout) requireStaleScan(t *testing.T, bundle, name, body string) {
	t.Helper()
	in.write(t, name, body+"x")
	want := name + " no longer matches the fetched scan; review it again: verdict fetch-local o/r mine --scan ."
	if ref := in.freshness(t, bundle); ref == nil || ref.Code != "coverage-stale" || ref.Message != want {
		t.Errorf("after an edit: %v, want coverage-stale %q", ref, want)
	}
	in.write(t, name, body)
}

const (
	contentBase     = "one\n"
	contentReviewed = "reviewed\n"
	contentOther    = "nobody read this\n"
)

// Main refused any tracked diff over 4 MiB as changed, although nothing was.
func TestLargeUntouchedDiffIsFresh(t *testing.T) {
	in, app := newCheckout(t)
	in.write(t, app, contentBase)
	in.write(t, "package-lock.json", "{}\n")
	in.steps(t, []string{"add", "."}, []string{"commit", "-qm", "one"})
	in.write(t, app, contentReviewed)
	in.write(t, "package-lock.json", strings.Repeat("a line of a lock file that is longer than most\n", 5<<20/47))
	var human, diag bytes.Buffer
	var streamed []string
	req := worktreeReq(nil, &human, &diag, &streamed)
	req.Commander, req.RepoRoot = testkit.CommanderIn(in.dir, coreexec.Runner{OutputCap: coreexec.FetchOutputCap}), in.dir
	if _, err := RunLocal(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if ref := in.freshness(t, in.bundle()); ref != nil {
		t.Errorf("nothing changed, and it reads as %s: %s", ref.Code, ref.Message)
	}
}

// Two fetches of the same edit over two bases show the same diff, and are two
// states: a receipt of one must not answer for the other.
func TestSameEditOverAnotherBaseIsAnotherState(t *testing.T) {
	in, app := newCheckout(t)
	t.Chdir(in.dir) // --scan is read where it is typed
	in.write(t, app, contentBase)
	in.write(t, "other.txt", "one\n")
	in.steps(t, []string{"add", "."}, []string{"commit", "-qm", "one"}, []string{"branch", "elsewhere"})
	in.write(t, "other.txt", "two\n")
	in.steps(t, []string{"commit", "-qam", "two"})
	in.write(t, app, contentReviewed)
	for _, scan := range [][]string{nil, {"app.txt"}} {
		in.steps(t, []string{"switch", "-q", "main"})
		state, diff := in.fetchedState(t, scan)
		in.steps(t, []string{"switch", "-q", "elsewhere"})
		if other, same := in.fetchedState(t, scan); other == state || same != diff {
			t.Errorf("scan %v: states %s and %s over diffs %s and %s, want two states over one diff", scan, state, other, diff, same)
		}
	}
}

func (in checkout) fetchedState(t *testing.T, scan []string) (state, diff string) {
	t.Helper()
	bundle, err := in.fetchLocal(t, &LocalFlags{Scan: scan})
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
	in, app := newCheckout(t)
	in.write(t, app, contentBase)
	in.steps(t, []string{"add", "."}, []string{"commit", "-qm", "one"})
	in.write(t, app, contentReviewed)
	bundle, err := in.fetchLocal(t, &LocalFlags{})
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(bundle, "full.diff"), "another diff\n")
	if got := readcommon.OpenBundle(bundle).Reviewed(); got != "" {
		t.Errorf("a replaced diff is still named %q", got)
	}
}
