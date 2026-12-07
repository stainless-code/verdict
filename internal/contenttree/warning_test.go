package contenttree_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/contenttree"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/testenv"
)

// TestAGitWarningNeverReachesParsedOutput makes git write to stderr on every
// successful call (GIT_TRACE) and runs the whole naming and snapshot path
// through verify's watchdog, which captures the two streams together unless
// asked not to. The CRLF file makes the snapshot read a cleaned blob back,
// and the committed .gitignore under .verdict is restored from its blob.
//
// Break killed: parsing the watchdog's combined capture reads the trace lines
// as records, and every step below refuses.
func TestAGitWarningNeverReachesParsedOutput(t *testing.T) { //nolint:revive // one repository walked through every parsing step
	root := t.TempDir()
	git(t, root, "init", "-q")
	write(t, root, ".gitattributes", "*.go text\n")
	write(t, root, "app.go", "package app\n")
	write(t, root, ".verdict/.gitignore", "/state/\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "c")
	head := git(t, root, "rev-parse", "HEAD^{tree}")
	write(t, root, "app.go", "package app\r\n")
	g := contenttree.Git{
		Cmdr: coreexec.Watchdog{}, Root: root,
		Env: append(testenv.Base(nil), "GIT_TRACE=1"),
	}

	if got, err := g.Worktree(t.Context()); err != nil || got != head {
		t.Fatalf("Worktree = %q, %v; want HEAD's tree %s", got, err, head)
	}
	if got, err := g.Commit(t.Context(), "HEAD"); err != nil || got != head {
		t.Fatalf("Commit = %q, %v; want %s", got, err, head)
	}
	dest := filepath.Join(t.TempDir(), "snap")
	content, err := g.Snapshot(t.Context(), dest)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if content.Tree != head {
		t.Errorf("snapshot tree = %s, want %s", content.Tree, head)
	}
	for path, want := range map[string]string{"app.go": "package app\n", ".verdict/.gitignore": "/state/\n"} {
		got, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(path)))
		if err != nil || string(got) != want {
			t.Errorf("snapshot %s = %q, %v; want %q", path, got, err, want)
		}
	}
}

// TestAFailedGitCallNamesTheFatalLine pins the reason an error carries when
// git printed other lines on stderr first: over a corrupt index, GIT_TRACE's
// line and git's own `error:` line both come ahead of the fatal one.
//
// Break killed: taking stderr's first line names the trace line instead.
func TestAFailedGitCallNamesTheFatalLine(t *testing.T) {
	root := t.TempDir()
	git(t, root, "init", "-q")
	write(t, root, ".git/index", "not an index, and long enough for git to read its header\n")
	g := contenttree.Git{
		Cmdr: coreexec.Watchdog{}, Root: root,
		Env: append(testenv.Base(nil), "GIT_TRACE=1"),
	}
	_, err := g.Worktree(t.Context())
	if err == nil || !strings.Contains(err.Error(), "fatal: index file corrupt") || strings.Contains(err.Error(), "trace:") {
		t.Errorf("Worktree over a corrupt index = %v, want git's fatal line alone", err)
	}
}
