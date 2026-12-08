package fetchcore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	extensioncore "github.com/stainless-code/verdict/internal/core/extension"
	"github.com/stainless-code/verdict/internal/testenv"
)

// A test's program lives under the system temporary directory, which anyone can
// write above the test's own folder.
func TestMain(m *testing.M) {
	extensioncore.OthersWrite = testenv.PastSystemTemp(extensioncore.OthersWrite)
	os.Exit(testenv.Main(m))
}

// evidenceFixture is a checkout with a committed change on a branch, and a
// settings file allowing one shell extension that reports a candidate on every
// file in its view.
type evidenceFixture struct {
	env                     map[string]string
	host                    *extensionHost
	root, settings, program string
}

// extensionHost is verdict's side of a run: what joins HOME in its own
// environment, which no program inherits, and the warnings it raised.
type extensionHost struct{ env, warnings []string }

const evidenceScript = `#!/bin/sh
cat >/dev/null
[ -f boom ] && exit 7
printf '%s\n' '{"type":"hello","protocol_version":"1","kind":"evidence","name":"files","version":"1","methods":["scan"]}'
printf '{"type":"result","status":"complete","candidates":['
sep=""
for f in $(find . -type f | sed 's|^\./||' | LC_ALL=C sort); do
  printf '%s{"rule_id":"seen","path":"%s","line":1,"severity":"informational","message":"%s"}' "$sep" "$f" "$(head -n 1 "$f")"
  sep=","
done
printf ']}\n'
`

func newEvidenceFixture(t *testing.T, script string) evidenceFixture {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("no extension sandbox on " + runtime.GOOS)
	}
	if runtime.GOOS == "linux" {
		probe := exec.CommandContext(t.Context(), "bwrap", "--ro-bind", "/", "/", "--unshare-pid", "--unshare-net", "true")
		probe.WaitDelay = 10 * time.Second
		if err := probe.Run(); err != nil {
			testenv.SkipMechanismf(t, "no usable bubblewrap: %v", err)
		}
	}
	fx := evidenceFixture{
		root: t.TempDir(), settings: filepath.Join(t.TempDir(), "settings.json"), host: &extensionHost{},
	}
	fx.program = filepath.Join(t.TempDir(), "verdict-evidence-files")
	if err := os.WriteFile(fx.program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(script))
	raw, err := json.Marshal(map[string]any{
		"privacy": map[string]any{"exclusions": []string{"private/**"}},
		"extensions": map[string]any{"files": map[string]any{
			"kind": "evidence", "path": fx.program, "sha256": hex.EncodeToString(sum[:]),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, fx.settings, string(raw))
	t.Chdir(fx.root)
	fx.git(t, "init", "-q", "-b", "main")
	fx.git(t, "config", "user.email", "t@example.com")
	fx.git(t, "config", "user.name", "t")
	fx.write(t, "app.txt", "base\n")
	fx.write(t, "private/notes.txt", "withheld\n")
	fx.write(t, ".env", "KEY=value\n")
	fx.git(t, "add", "-A", "-f")
	fx.git(t, "commit", "-q", "-m", "base")
	fx.git(t, "checkout", "-q", "-b", "change")
	fx.write(t, "app.txt", "committed change\n")
	fx.git(t, "commit", "-q", "-am", "change")
	return fx
}

func (fx evidenceFixture) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = fx.root
	cmd.Env = append(testenv.Base(nil), "HOME="+t.TempDir())
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (fx evidenceFixture) write(t *testing.T, rel, body string) {
	t.Helper()
	path := filepath.Join(fx.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, body)
}

// run is one fetch-local with the given flags, returning the bundle directory.
func (fx evidenceFixture) run(t *testing.T, flags *LocalFlags) (string, error) {
	t.Helper()
	var human, diag bytes.Buffer
	var streamed []string
	req := worktreeReq(nil, &human, &diag, &streamed)
	req.Commander = coreexec.Runner{}
	req.ExtensionRunner = coreexec.Watchdog{}
	req.ExtensionEnviron = append([]string{"HOME=" + t.TempDir()}, fx.host.env...)
	req.SettingsPath = fx.settings
	req.Env = map[string]string{"HOME": t.TempDir(), "PATH": os.Getenv("PATH")}
	maps.Copy(req.Env, fx.env)
	req.Flags = *flags
	_, err := RunLocal(context.Background(), req)
	fx.host.warnings = streamed
	return filepath.Join(fx.root, ".verdict", "state", "local-mine"), err
}

func readRecord(t *testing.T, dir string) extensionEvidence {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "extension-evidence.json"))
	if err != nil {
		t.Fatal(err)
	}
	var record extensionEvidence
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

func candidatePaths(record extensionEvidence) []string {
	var out []string
	for _, c := range record.Extensions[0].Candidates {
		out = append(out, c.Path+"="+c.Message)
	}
	return out
}

// fetched is one successful fetch-local, returning the bundle directory.
func (fx evidenceFixture) fetched(t *testing.T, flags *LocalFlags) string {
	t.Helper()
	flags.HeadControls = true
	dir, err := fx.run(t, flags)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestEvidenceSeesTheReviewedContent pins what the program is shown of a
// committed branch, what it is never shown, and where its report lands.
func TestEvidenceSeesTheReviewedContent(t *testing.T) {
	fx := newEvidenceFixture(t, evidenceScript)
	fx.write(t, "app.txt", "uncommitted change\n")
	fx.write(t, "untracked.txt", "untracked\n")

	dir := fx.fetched(t, &LocalFlags{BaseRef: "main", Evidence: []string{"files", "files"}})
	record := readRecord(t, dir)
	if record.SchemaVersion != "1" || len(record.Extensions) != 1 {
		t.Fatalf("record = %+v", record)
	}
	if want := []string{"app.txt=committed change"}; !slices.Equal(candidatePaths(record), want) {
		t.Errorf("candidates = %q, want %q: the committed head, without the secret or the private file",
			candidatePaths(record), want)
	}
	if got := record.Extensions[0].Candidates[0]; !got.ChangedHunk {
		t.Errorf("changed_hunk = false for the changed line")
	}
	if want := fx.git(t, "rev-parse", "HEAD^{tree}"); record.ContentTree != want {
		t.Errorf("content_tree = %q, want %q", record.ContentTree, want)
	}
	reportHolds(t, dir, "extension:files", "A clean or empty scan never means safe.", "informational seen at app.txt:1")
}

// TestEvidenceWarnsThatProcessEnvironmentsAreReadable: only Seatbelt leaves
// the programs able to read verdict's own environment.
func TestEvidenceWarnsThatProcessEnvironmentsAreReadable(t *testing.T) {
	fx := newEvidenceFixture(t, evidenceScript)
	fx.host.env = []string{"GH_TOKEN=hunter2hunter2"}
	fx.fetched(t, &LocalFlags{BaseRef: "main", Evidence: []string{"files"}})
	got := slices.DeleteFunc(fx.host.warnings, func(w string) bool { return !strings.Contains(w, "kern.procargs2") })
	var want []string
	if runtime.GOOS == "darwin" {
		want = []string{"sandbox-exec cannot hide other processes' environments from an extension " +
			"(macOS kern.procargs2), and verdict's own environment carries GH_TOKEN — unset them, or run it " +
			"in a Linux VM (docs/manual.md, Other processes' environments on macOS)"}
	}
	if !slices.Equal(got, want) {
		t.Errorf("warnings = %q, want %q", got, want)
	}
}

func reportHolds(t *testing.T, dir string, wants ...string) {
	t.Helper()
	report, err := os.ReadFile(filepath.Join(dir, "context.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range wants {
		if !strings.Contains(string(report), want) {
			t.Errorf("context.txt lacks %q:\n%s", want, report)
		}
	}
}

// TestEvidenceOfUncommittedContent pins the staged and working-tree views, and
// that no earlier report outlives a fetch that did not make one.
func TestEvidenceOfUncommittedContent(t *testing.T) {
	fx := newEvidenceFixture(t, evidenceScript)
	fx.write(t, "app.txt", "staged change\n")
	fx.git(t, "add", "app.txt")
	fx.write(t, "app.txt", "unstaged change\n")
	evidence := []string{"files"}

	staged := fx.git(t, "write-tree")
	record := readRecord(t, fx.fetched(t, &LocalFlags{Staged: true, Evidence: evidence}))
	if want := []string{"app.txt=staged change"}; !slices.Equal(candidatePaths(record), want) || record.ContentTree != staged {
		t.Errorf("staged: candidates = %q tree %q, want %q and tree %q", candidatePaths(record), record.ContentTree, want, staged)
	}
	record = readRecord(t, fx.fetched(t, &LocalFlags{Evidence: evidence}))
	if want := []string{"app.txt=unstaged change"}; !slices.Equal(candidatePaths(record), want) {
		t.Errorf("working tree: candidates = %q, want %q", candidatePaths(record), want)
	}

	noReport(t, fx.fetched(t, &LocalFlags{}), "a fetch without --evidence")

	dir := fx.fetched(t, &LocalFlags{Evidence: evidence})
	fx.write(t, "boom", "fail\n")
	fx.git(t, "add", "boom")
	_, err := fx.run(t, &LocalFlags{HeadControls: true, Staged: true, Evidence: evidence})
	if ref, ok := errors.AsType[*core.RefusalError](err); !ok || ref.Code != "extension-failed" {
		t.Fatalf("err = %v, want extension-failed", err)
	}
	noReport(t, dir, "a refused fetch")
}

func noReport(t *testing.T, dir, after string) {
	t.Helper()
	for _, gone := range []string{"extension-evidence.json", "context.txt"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Errorf("%s survived %s (err %v)", gone, after, err)
		}
	}
}

// TestNoEarlierReportBesideANewDiff pins that a fetch refused after it wrote
// its diff leaves no report from the fetch before it.
func TestNoEarlierReportBesideANewDiff(t *testing.T) {
	fx := newEvidenceFixture(t, evidenceScript)
	dir := fx.fetched(t, &LocalFlags{BaseRef: "main", Evidence: []string{"files"}})
	fx.write(t, "app.txt", "another change\n")
	fx.git(t, "commit", "-q", "-am", "another")

	fx.env = map[string]string{"REVIEW_MAX_BYTES": "1"}
	if _, err := fx.run(t, &LocalFlags{HeadControls: true, BaseRef: "main"}); err == nil {
		t.Fatal("a diff over the cap was accepted")
	}
	diff, err := os.ReadFile(filepath.Join(dir, "full.diff"))
	if err != nil || !strings.Contains(string(diff), "another change") {
		t.Fatalf("the refusal came before the new diff (err %v):\n%s", err, diff)
	}
	noReport(t, dir, "a fetch refused after its diff was written")
}

// TestAFailedCleanupIsRetried pins that a fetch which could not remove an old
// report's context leaves the next one knowing there is one to remove.
func TestAFailedCleanupIsRetried(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a directory's mode does not stop this removal here")
	}
	dir, stuck := stuckContext(t)
	if ref := dropOldEvidence(&fetchRunCtx{dir: dir}); ref == nil {
		t.Fatal("a cleanup that could not remove the context passed")
	}
	if err := os.Chmod(stuck, 0o700); err != nil {
		t.Fatal(err)
	}
	if ref := dropOldEvidence(&fetchRunCtx{dir: dir}); ref != nil {
		t.Fatal(ref)
	}
	requireAbsent(t, dir, "context", "context.txt", "extension-evidence.json")
}

func requireAbsent(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is still beside the new diff (err %v)", name, err)
		}
	}
}

// stuckContext is a bundle holding an old report whose context cannot be
// removed until stuck is writable again.
func stuckContext(t *testing.T) (dir, stuck string) {
	t.Helper()
	dir = t.TempDir()
	stuck = filepath.Join(dir, "context")
	if err := errors.Join(
		os.Mkdir(stuck, 0o700),
		os.WriteFile(filepath.Join(stuck, "000.md"), []byte("an old report"), 0o600),
		os.WriteFile(filepath.Join(dir, "context.txt"), []byte("an old report"), 0o600),
		os.WriteFile(filepath.Join(dir, "extension-evidence.json"), []byte("{}"), 0o600),
		os.Chmod(stuck, 0o500),
	); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(stuck, 0o700) }) //nolint:errcheck // the test restores it unless it failed
	return dir, stuck
}

// TestEvidenceViewFollowsRenames pins that renaming a withheld file does not
// hand its content to the program under the new name.
func TestEvidenceViewFollowsRenames(t *testing.T) {
	fx := newEvidenceFixture(t, evidenceScript)
	fx.git(t, "mv", ".env", "settings.txt")
	fx.git(t, "mv", "private/notes.txt", "public.txt")
	fx.git(t, "commit", "-q", "-m", "rename")

	record := readRecord(t, fx.fetched(t, &LocalFlags{BaseRef: "main", Evidence: []string{"files"}}))
	if want := []string{"app.txt=committed change"}; !slices.Equal(candidatePaths(record), want) {
		t.Errorf("candidates = %q, want %q", candidatePaths(record), want)
	}
}

// TestEvidenceRefuses pins that a refused run leaves no new bundle, and that
// the allowlist and the pins are checked before one exists.
func TestEvidenceRefuses(t *testing.T) {
	fx := newEvidenceFixture(t, "#!/bin/sh\nexit 7\n")
	branch := func(f LocalFlags) *LocalFlags {
		f.HeadControls, f.BaseRef = true, "main"
		return &f
	}
	cases := []struct {
		flags *LocalFlags
		name  string
		code  string
	}{
		{name: "failing program", flags: branch(LocalFlags{Evidence: []string{"files"}}), code: "extension-failed"},
		{name: "unlisted", flags: branch(LocalFlags{Evidence: []string{"files", "other"}}), code: "extension-unlisted"},
		{name: "preview", flags: branch(LocalFlags{Evidence: []string{"files"}, Preview: true}), code: "bad-flags"},
		{
			name: "scan", flags: &LocalFlags{HeadControls: true, Evidence: []string{"files"}, Scan: []string{"app.txt"}},
			code: "bad-flags",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { fx.refused(t, tc.flags, tc.code) })
	}
	mustWrite(t, fx.program, "#!/bin/sh\n# edited\n")
	_, err := fx.run(t, branch(LocalFlags{Evidence: []string{"files"}}))
	if ref, ok := errors.AsType[*core.RefusalError](err); !ok || ref.Code != "extension-digest-mismatch" {
		t.Errorf("edited program: err = %v, want extension-digest-mismatch", err)
	}
}

// refused is one fetch-local that must refuse with code and leave no bundle.
func (fx evidenceFixture) refused(t *testing.T, flags *LocalFlags, code string) {
	t.Helper()
	dir, err := fx.run(t, flags)
	if ref, ok := errors.AsType[*core.RefusalError](err); !ok || ref.Code != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("a bundle was left behind (err %v)", err)
	}
}
