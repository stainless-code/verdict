package fetchcore

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/readcommon"
)

type editAfterNaming struct {
	path, body    string
	stage, edited bool
}

func (c *editAfterNaming) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	res, err := coreexec.Runner{}.Run(ctx, cmd)
	if !c.edited && gitcmd.Subcommand(cmd.Argv) == "write-tree" {
		c.edited = true
		if werr := c.rewrite(ctx); werr != nil {
			return res, werr
		}
	}
	return res, err
}

func (c *editAfterNaming) rewrite(ctx context.Context) error {
	if err := os.WriteFile(c.path, []byte(c.body), 0o600); err != nil || !c.stage {
		return err
	}
	_, err := coreexec.Runner{}.Run(ctx, &core.Command{
		Argv: []string{"git", "-C", filepath.Dir(c.path), "add", "--", c.path},
	})
	return err
}

func (c *editAfterNaming) LookPath(tool string) error {
	_, err := exec.LookPath(tool)
	return err
}

func TestRunLocalBundleIsTheNamedContent(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.WaitDelay = 10 * time.Second
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("config", "user.email", "t@example.com")
	git("config", "user.name", "t")
	app := filepath.Join(root, "app.txt")
	mustWrite(t, app, "base\n")
	git("add", "app.txt")
	git("commit", "-q", "-m", "base")
	mustWrite(t, app, "reviewed edit\n")
	cmdr := &editAfterNaming{path: app, body: "unreviewed edit\n"}
	var human, diag bytes.Buffer
	var streamed []string
	req := worktreeReq(nil, &human, &diag, &streamed)
	req.Commander = cmdr
	req.Flags = LocalFlags{HeadControls: true}
	if _, err := RunLocal(context.Background(), req); err != nil {
		t.Fatalf("RunLocal: %v\n%s", err, diag.String())
	}
	if !cmdr.edited {
		t.Fatal("the content was never named")
	}
	bundle := filepath.Join(".verdict", "state", "local-mine")
	diff := mustRead(t, filepath.Join(bundle, "full.diff"))
	if !strings.Contains(diff, "+reviewed edit") || strings.Contains(diff, "unreviewed") {
		t.Fatalf("full.diff holds content other than the named tree's:\n%s", diff)
	}
	tree := readcommon.JSONStr(filepath.Join(bundle, "source.json"), "content_tree")
	if got := git("cat-file", "blob", tree+":app.txt"); got != "reviewed edit" {
		t.Errorf("content_tree %s holds app.txt %q, want the reviewed edit", tree, got)
	}
}

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type commitAfterHeadRead struct {
	commit    func()
	sawBase   bool
	committed bool
}

func (c *commitAfterHeadRead) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	res, err := coreexec.Runner{}.Run(ctx, cmd)
	_, args, _ := gitcmd.Split(cmd.Argv)
	joined := strings.Join(args, " ")
	switch {
	case strings.HasPrefix(joined, "merge-base"):
		c.sawBase = true
	case c.sawBase && !c.committed && joined == "rev-parse HEAD":
		c.committed = true
		c.commit()
	}
	return res, err
}

func (c *commitAfterHeadRead) LookPath(tool string) error {
	_, err := exec.LookPath(tool)
	return err
}

func TestRunLocalBranchBundleIsTheRecordedHead(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.WaitDelay = 10 * time.Second
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "t@example.com")
	git("config", "user.name", "t")
	app := filepath.Join(root, "app.txt")
	mustWrite(t, app, "base\n")
	git("add", "app.txt")
	git("commit", "-q", "-m", "base")
	git("checkout", "-q", "-b", "topic")
	mustWrite(t, app, "reviewed\n")
	git("commit", "-q", "-am", "reviewed")
	reviewed := git("rev-parse", "HEAD")
	cmdr := &commitAfterHeadRead{commit: func() {
		mustWrite(t, app, "landed later\n")
		git("commit", "-q", "-am", "later")
	}}
	var human, diag bytes.Buffer
	var streamed []string
	req := worktreeReq(nil, &human, &diag, &streamed)
	req.Commander = cmdr
	req.Flags = LocalFlags{HeadControls: true, BaseRef: "main"}
	if _, err := RunLocal(context.Background(), req); err != nil {
		t.Fatalf("RunLocal: %v\n%s", err, diag.String())
	}
	if !cmdr.committed {
		t.Fatal("HEAD never moved")
	}
	bundle := filepath.Join(".verdict", "state", "local-mine")
	if diff := mustRead(t, filepath.Join(bundle, "full.diff")); !strings.Contains(diff, "+reviewed") ||
		strings.Contains(diff, "landed later") {
		t.Fatalf("full.diff is not the recorded head's:\n%s", diff)
	}
	if tree := readcommon.JSONStr(filepath.Join(bundle, "source.json"), "content_tree"); tree != git("rev-parse", reviewed+"^{tree}") {
		t.Errorf("content_tree = %s, want the recorded head %s's tree", tree, reviewed)
	}
}

func TestStagedBundleIsTheNamedContent(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.WaitDelay = 10 * time.Second
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("config", "user.email", "t@example.com")
	git("config", "user.name", "t")
	app := filepath.Join(root, "app.txt")
	mustWrite(t, app, "base\n")
	git("add", "app.txt")
	git("commit", "-q", "-m", "base")
	mustWrite(t, app, "staged edit\n")
	git("add", "app.txt")
	cmdr := &editAfterNaming{path: app, body: "later edit\n", stage: true}
	var human, diag bytes.Buffer
	var streamed []string
	req := worktreeReq(nil, &human, &diag, &streamed)
	req.Commander = cmdr
	req.Flags = LocalFlags{HeadControls: true, Staged: true}
	if _, err := RunLocal(context.Background(), req); err != nil {
		t.Fatalf("RunLocal: %v\n%s", err, diag.String())
	}
	if !cmdr.edited {
		t.Fatal("the content was never named")
	}
	diff, err := os.ReadFile(filepath.Join(root, ".verdict", "state", "local-mine", "full.diff"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(diff), "+staged edit") || strings.Contains(string(diff), "later edit") {
		t.Errorf("the staged diff is not the named content:\n%s", diff)
	}
}

func TestStagedRefs(t *testing.T) {
	cases := []struct {
		want []string
		mode localMode
	}{
		{[]string{"base", "tree"}, localMode{baseSHA: "base", headSHA: "tree"}},
		{[]string{"empty", "tree"}, localMode{emptyTree: "empty", headSHA: "tree"}},
	}
	for _, tc := range cases {
		if got := tc.mode.stagedRefs(); !slices.Equal(got, tc.want) {
			t.Errorf("stagedRefs(base %q, head %q) = %q, want %q", tc.mode.baseSHA, tc.mode.headSHA, got, tc.want)
		}
	}
}

func scratchRepo(t *testing.T, initArgs ...string) (git func(...string) (string, error), app string) {
	t.Helper()
	root := t.TempDir()
	t.Chdir(root)
	git = func(args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.WaitDelay = 10 * time.Second
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	for _, args := range [][]string{
		append([]string{"init", "-q", "-b", "main"}, initArgs...),
		{"config", "user.email", "t@example.com"},
		{"config", "user.name", "t"},
	} {
		if out, err := git(args...); err != nil {
			t.Skipf("git %v: %v: %s", args, err, out)
		}
	}
	return git, filepath.Join(root, "app.txt")
}

func fetchLocal(t *testing.T, flags *LocalFlags) (string, error) {
	t.Helper()
	var human, diag bytes.Buffer
	var streamed []string
	req := worktreeReq(nil, &human, &diag, &streamed)
	req.Commander = coreexec.Runner{}
	req.Flags = *flags
	_, err := RunLocal(context.Background(), req)
	return filepath.Join(".verdict", "state", "local-mine"), err
}

func TestStagedReviewOfAnUnmergedIndexIsRefused(t *testing.T) {
	git, app := scratchRepo(t)
	step := func(body string, args ...string) {
		t.Helper()
		if body != "" {
			mustWrite(t, app, body)
		}
		if out, err := git(args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	step("base\n", "add", "app.txt")
	step("", "commit", "-q", "-m", "base")
	step("", "checkout", "-q", "-b", "other")
	step("theirs\n", "commit", "-q", "-am", "theirs")
	step("", "checkout", "-q", "main")
	step("ours\n", "commit", "-q", "-am", "ours")
	if _, err := git("merge", "other"); err == nil {
		t.Fatal("the merge did not conflict")
	}
	_, err := fetchLocal(t, &LocalFlags{Staged: true, HeadControls: true})
	ref, ok := errors.AsType[*core.RefusalError](err)
	if !ok || ref.Code != "conflicted-tree" || !strings.Contains(ref.Message, "unmerged paths") {
		t.Fatalf("err = %v, want conflicted-tree over the unmerged paths", err)
	}
}

func TestUnbornSHA256Repository(t *testing.T) {
	for name, flags := range map[string]LocalFlags{
		"staged":                      {Staged: true, HeadControls: true},
		"staged, in its own checkout": {Staged: true, HeadControls: true, Worktree: true},
	} {
		t.Run(name, func(t *testing.T) {
			requireUnbornDiff(t, &flags)
		})
	}
}

func requireUnbornDiff(t *testing.T, flags *LocalFlags) {
	t.Helper()
	git, app := scratchRepo(t, "--object-format=sha256")
	mustWrite(t, app, "first line\n")
	if out, err := git("add", "app.txt"); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	bundle, err := fetchLocal(t, flags)
	if err != nil {
		t.Fatal(err)
	}
	if diff := mustRead(t, filepath.Join(bundle, "full.diff")); !strings.Contains(diff, "+first line") {
		t.Errorf("full.diff lacks the staged file:\n%s", diff)
	}
}

func TestUnbornWorkingTreeReview(t *testing.T) {
	for name, initArgs := range map[string][]string{
		"sha1":   {"--object-format=sha1"},
		"sha256": {"--object-format=sha256"},
	} {
		for mode, flags := range map[string]LocalFlags{
			"in place":            {HeadControls: true},
			"in its own checkout": {HeadControls: true, Worktree: true},
		} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				requireUnbornWorkingTree(t, initArgs, &flags)
			})
		}
	}
}

func requireUnbornWorkingTree(t *testing.T, initArgs []string, flags *LocalFlags) {
	t.Helper()
	git, app := scratchRepo(t, initArgs...)
	mustWrite(t, app, "first line\n")
	mustWrite(t, "marked.txt", "marked line\n")
	mustWrite(t, "edited.txt", "staged line\n")
	mustWrite(t, "loose.txt", "loose line\n")
	for _, args := range [][]string{{"add", "app.txt", "edited.txt"}, {"add", "-N", "marked.txt"}} {
		if out, err := git(args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	mustWrite(t, "edited.txt", "staged line\nedited line\n")
	bundle, err := fetchLocal(t, flags)
	if err != nil {
		t.Fatalf("fetch-local on a repository with no commit: %v", err)
	}
	requireUnbornTreeDiff(t, mustRead(t, filepath.Join(bundle, "full.diff")))
	requireUnbornBundleFresh(t, bundle)
}

func requireUnbornTreeDiff(t *testing.T, diff string) {
	t.Helper()
	for _, want := range []string{"+++ b/app.txt", "+first line", "+++ b/marked.txt", "+marked line", "+++ b/edited.txt", "+edited line"} {
		if !strings.Contains(diff, want) {
			t.Errorf("full.diff lacks %q:\n%s", want, diff)
		}
	}
	if strings.Contains(diff, "loose.txt") {
		t.Errorf("full.diff names the untracked file:\n%s", diff)
	}
}

func requireUnbornBundleFresh(t *testing.T, bundle string) {
	t.Helper()
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	fresh := func() *core.RefusalError {
		return readcommon.CheckLocalFresh(t.Context(), coreexec.Runner{}, root, bundle)
	}
	if ref := fresh(); ref != nil {
		t.Fatalf("the unchanged working tree reads as %s: %s", ref.Code, ref.Message)
	}
	mustWrite(t, "edited.txt", "staged line\nedited again\n")
	if ref := fresh(); ref == nil || ref.Code != "coverage-stale" {
		t.Errorf("an edited working tree = %v, want coverage-stale", ref)
	}
}

func requireNoCommitRefusal(t *testing.T, staged bool) {
	t.Helper()
	_, err := fetchLocal(t, &LocalFlags{Staged: staged})
	ref, ok := errors.AsType[*core.RefusalError](err)
	if !ok || ref.Code != "controls-unavailable" || !ref.NoCommit {
		t.Errorf("staged %v: refusal = %v, want controls-unavailable for a missing first commit", staged, err)
	}
}

func requireGit(t *testing.T, git func(...string) (string, error), args ...string) string {
	t.Helper()
	out, err := git(args...)
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return out
}

func TestAReviewBeforeTheFirstCommitSaysWhatIsMissing(t *testing.T) {
	git, app := scratchRepo(t)
	mustWrite(t, app, "one\n")
	requireNoCommitRefusal(t, false)
	requireGit(t, git, "add", "app.txt")
	requireNoCommitRefusal(t, true)
}

// demo keeps its bundle outside the checkout: nothing to warn about.
func TestAThrowawayBundleNamesNoContent(t *testing.T) {
	git, app := scratchRepo(t)
	mustWrite(t, app, "one\n")
	requireGit(t, git, "add", "app.txt")
	requireGit(t, git, "commit", "-q", "-m", "base")
	mustWrite(t, app, "two\n")
	var human, diag bytes.Buffer
	var streamed []string
	req := worktreeReq(nil, &human, &diag, &streamed)
	req.Commander = coreexec.Runner{}
	req.Flags = LocalFlags{HeadControls: true, RepoLayerRoot: filepath.Dir(app)}
	resp, err := RunLocal(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(append(streamed, resp.Warnings...), "\n"); strings.Contains(text, "could not name") {
		t.Errorf("warnings = %s", text)
	}
}

func TestAFetchFromASubfolderNamesEveryUntrackedFile(t *testing.T) {
	git, app := scratchRepo(t)
	// macOS keeps its temporary folder behind a link, and the CLI passes git's
	// own spelling of the root.
	root, err := filepath.EvalSymlinks(filepath.Dir(app))
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, app, "one\n")
	requireGit(t, git, "add", "app.txt")
	requireGit(t, git, "commit", "-q", "-m", "base")
	mustWrite(t, app, "two\n")
	mustWrite(t, filepath.Join(root, "root-new.txt"), "new\n")
	if err := os.MkdirAll(filepath.Join(root, "pkg", ".verdict"), 0o750); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "pkg", "new.txt"), "new\n")
	mustWrite(t, filepath.Join(root, "pkg", ".verdict", "config.json"), "{}\n")
	t.Chdir(filepath.Join(root, "pkg"))
	var human, diag bytes.Buffer
	var streamed []string
	req := worktreeReq(nil, &human, &diag, &streamed)
	req.Commander, req.RepoRoot = coreexec.Runner{}, root
	req.Flags = LocalFlags{HeadControls: true}
	resp, err := RunLocal(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	const want = "untracked files excluded from bundle (3): pkg/.verdict/config.json pkg/new.txt root-new.txt (stage or commit to include)"
	if !slices.Contains(resp.Warnings, want) {
		t.Errorf("warnings = %q, want %q", resp.Warnings, want)
	}
	if got := readcommon.UntrackedNote(filepath.Join(root, ".verdict", "state", "local-mine")); got !=
		"3 untracked files were not reviewed: pkg/.verdict/config.json, pkg/new.txt, root-new.txt" {
		t.Errorf("source.json keeps %q", got)
	}
}
