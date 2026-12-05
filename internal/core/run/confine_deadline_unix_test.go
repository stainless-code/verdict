//go:build !windows

package run

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/gitcmd"
)

type hungSnapshotGit struct {
	viewAgent
	read core.Result
}

func (g *hungSnapshotGit) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if gitcmd.Subcommand(cmd.Argv) != "ls-files" {
		return g.viewAgent.Run(ctx, cmd)
	}
	res, err := (coreexec.Watchdog{}).Run(ctx, &core.Command{
		Argv: []string{"/bin/sh", "-c", "exec /bin/sleep 30"},
	})
	g.read = res
	return res, err
}

func TestReviewSnapshotKillsHungGitAtDeadline(t *testing.T) {
	t.Parallel()
	root := confinedRoot(t)
	git := &hungSnapshotGit{}
	req := request(root, git)
	req.TimeoutRaw = "1"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	_, ref := Run(ctx, req)
	if ref == nil || ref.Code != "agent-timeout" || !strings.Contains(ref.Message, "review snapshot") {
		t.Errorf("refusal = %v, want agent-timeout naming the review snapshot", ref)
	}
	if !git.read.TimedOut || git.read.ExitCode != 137 {
		t.Errorf("hung git timedOut = %v, exit = %d, want true and 137", git.read.TimedOut, git.read.ExitCode)
	}
	if ctx.Err() != nil || len(git.launches()) != 0 {
		t.Errorf("parent context = %v, agent launches = %d, want live context and no launches", ctx.Err(), len(git.launches()))
	}
}
