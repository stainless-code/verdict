//go:build !windows

package run

import (
	"context"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/gitcmd"
)

// snapshotChild runs outside the fake clock. Its stdout confirms it is
// running before the fixture lets the snapshot's virtual deadline expire.
type snapshotChild struct {
	start   chan struct{}
	started chan struct{}
	done    chan childResult
	cancel  context.CancelFunc
}

type childResult struct {
	err error
	res core.Result
}

type childStarted chan struct{}

func (s childStarted) Write(p []byte) (int, error) {
	close(s)
	return len(p), nil
}

func startSnapshotChild(t *testing.T) *snapshotChild {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	child := &snapshotChild{
		start:   make(chan struct{}),
		started: make(chan struct{}),
		done:    make(chan childResult, 1),
		cancel:  cancel,
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-child.start:
		}
		res, err := (coreexec.Watchdog{}).Run(ctx, &core.Command{
			Argv:      []string{"/bin/sh", "-c", "printf started; exec /bin/sleep 120"},
			StdoutTap: childStarted(child.started),
		})
		child.done <- childResult{res: res, err: err}
	}()
	return child
}

type hungSnapshotGit struct { //nolint:govet // the embedded view agent reads first, then what the child returned
	viewAgent
	child      *snapshotChild
	result     childResult
	cleanupGit bool
}

func (g *hungSnapshotGit) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if gitcmd.Subcommand(cmd.Argv) == "worktree" && ctx.Err() != nil {
		g.cleanupGit = true
	}
	if gitcmd.Subcommand(cmd.Argv) != "ls-files" {
		return g.viewAgent.Run(ctx, cmd)
	}
	close(g.child.start)
	select {
	case <-g.child.started:
		<-ctx.Done()
		g.child.cancel()
		g.result = <-g.child.done
	case g.result = <-g.child.done:
	}
	return g.result.res, g.result.err
}

func TestReviewSnapshotKillsHungGitAtDeadline(t *testing.T) {
	t.Parallel()
	root := confinedRoot(t)
	git := &hungSnapshotGit{child: startSnapshotChild(t)}
	req := request(root, git)
	req.TimeoutRaw = "1"

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		_, ref := Run(ctx, req)
		assertSnapshotTimeoutRefusal(t, ref)
		if ctx.Err() != nil || len(git.launches()) != 0 {
			t.Errorf("parent context = %v, agent launches = %d, want live context and no launches", ctx.Err(), len(git.launches()))
		}
	})
	assertHungSnapshotCleanup(t, git, req.Env["TMPDIR"])
}

func assertHungSnapshotCleanup(t *testing.T, git *hungSnapshotGit, snapshotParent string) {
	t.Helper()
	if git.cleanupGit {
		t.Error("timed-out snapshot launched Git cleanup under its expired context")
	}
	entries, err := os.ReadDir(snapshotParent)
	if err != nil || len(entries) != 0 {
		t.Errorf("snapshot parent contains %v (%v), want no snapshot or staging directory", entries, err)
	}
	if git.result.err != nil || git.result.res.ExitCode != 137 {
		t.Errorf("hung git result = %+v, error = %v, want watchdog kill with exit 137", git.result.res, git.result.err)
	}
}

func assertSnapshotTimeoutRefusal(t *testing.T, ref *core.RefusalError) {
	t.Helper()
	if ref == nil || ref.Code != "agent-timeout" || !strings.Contains(ref.Message, "Git timed out") {
		t.Fatalf("refusal = %v, want agent-timeout naming the review snapshot", ref)
	}
	if hint := core.VerbRefusalHint("run", ref); !strings.Contains(hint, "lock files") {
		t.Errorf("hint = %q, want Git troubleshooting", hint)
	}
}
