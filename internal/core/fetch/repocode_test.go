package fetchcore

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/testkit"
)

func TestRunLocalRunsNoRepoCode(t *testing.T) {
	for _, tc := range []struct {
		name      string
		flags     LocalFlags
		born      bool
		worktrees bool
	}{
		{name: "worktree", flags: LocalFlags{HeadControls: true}, born: true},
		{name: "isolated", flags: LocalFlags{HeadControls: true, Worktree: true}, born: true, worktrees: true},
		{name: "unborn-scan", flags: LocalFlags{HeadControls: true, Scan: []string{"app.txt"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Chdir(root)
			code := armedCheckout(t, root, tc.born, tc.worktrees)
			runLocalReal(t, &tc.flags)
			if ran := code.Ran(t, "clean"); len(ran) > 0 {
				t.Errorf("fetch-local ran repository-controlled code: %q", ran)
			}
		})
	}
}

func runLocalReal(t *testing.T, flags *LocalFlags) {
	t.Helper()
	var human, diag bytes.Buffer
	var streamed []string
	req := worktreeReq(nil, &human, &diag, &streamed)
	req.Commander = coreexec.Runner{}
	req.Flags = *flags
	if _, err := RunLocal(context.Background(), req); err != nil {
		t.Fatalf("RunLocal: %v\n%s", err, diag.String())
	}
}

func armedCheckout(t *testing.T, root string, born, worktrees bool) testkit.RepoCode {
	t.Helper()
	repoCodeFixture(t, root, born)
	code := testkit.ArmRepoCode(t, root)
	if worktrees {
		code.Worktrees(t, root)
	}
	return code
}

func repoCodeFixture(t *testing.T, root string, born bool) {
	t.Helper()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.WaitDelay = 10 * time.Second
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "t@example.com")
	git("config", "user.name", "t")
	app := filepath.Join(root, "app.txt")
	mustWrite(t, app, "base\n")
	git("add", "app.txt")
	if born {
		git("commit", "-q", "-m", "base")
		mustWrite(t, app, strings.Repeat("reviewed edit\n", 2))
	}
}
