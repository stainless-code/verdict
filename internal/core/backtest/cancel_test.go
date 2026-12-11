package backtest

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
)

func twoHunkRepo(t *testing.T) (r *repo, base, fix string) {
	t.Helper()
	r = newRepo(t)
	r.write("a.txt", "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n")
	base = r.commit("feat: base")
	r.switchNew("feature")
	r.write("a.txt", "one\ntwo-bug\nthree\nfour\nfive\nsix\nseven\neight\nnine-bug\nten\n")
	r.commit("feat: pass the values through")
	r.switchMain()
	r.merge("feature", "Merge pull request #21 from acme/feature")
	r.write("a.txt", "one\ntwo-fixed\nthree\nfour\nfive\nsix\nseven\neight\nnine-fixed\nten\n")
	fix = r.commit("fix: repair both values")
	return r, base, fix
}

type cancelAfter struct {
	inner  core.Commander
	stop   func(*core.Command) bool
	cancel context.CancelFunc
	after  [][]string
	fired  bool
}

func (c *cancelAfter) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if c.fired {
		c.after = append(c.after, cmd.Argv)
	}
	detached := c.fired
	if !c.fired && c.stop(cmd) {
		c.fired = true
		c.cancel()
		detached = true
	}
	if detached {
		return c.inner.Run(context.WithoutCancel(ctx), cmd)
	}
	return c.inner.Run(ctx, cmd)
}

func twoMarkerRepo(t *testing.T) (r *repo, base, older string) {
	t.Helper()
	r = newRepo(t)
	r.write("main.go", "package main\n")
	base = r.commit("feat: base")
	r.write("main.go", "package main\n\n// one\n")
	older = r.commit("fix: add marker one")
	r.write("main.go", "package main\n\n// one\n// two\n")
	r.commit("fix: add marker two")
	return r, base, older
}

func TestMineCanceledBetweenSeeds(t *testing.T) {
	t.Parallel()
	r, base, older := twoMarkerRepo(t)
	ctx, cancel := context.WithCancel(t.Context())
	cmdr := &cancelAfter{
		inner: coreexec.Runner{MissingTool: true}, cancel: cancel,
		stop: func(cmd *core.Command) bool { return slices.Contains(cmd.Argv, "--numstat") },
	}
	_, ref := Run(ctx, &Request{
		Runtime: &core.Runtime{Commander: cmdr, Env: userEnv(t, nil)}, RepoRoot: r.dir,
		Mode: modeMine, Since: base, Until: "HEAD",
	})
	if !cmdr.fired {
		t.Fatal("the cancel never fired")
	}
	if ref == nil || ref.Code != "canceled" {
		t.Fatalf("refusal = %+v; want canceled", ref)
	}
	for _, argv := range cmdr.after {
		if slices.Contains(argv, older) {
			t.Errorf("command for the next seed spawned after the cancel: %v", argv)
		}
	}
}

func TestMineCanceledBetweenLines(t *testing.T) {
	t.Parallel()
	r, base, _ := twoHunkRepo(t)
	ctx, cancel := context.WithCancel(t.Context())
	cmdr := &cancelAfter{
		inner: coreexec.Runner{MissingTool: true}, cancel: cancel,
		stop: func(cmd *core.Command) bool { return slices.Contains(cmd.Argv, "grep") },
	}
	_, ref := Run(ctx, &Request{
		Runtime: &core.Runtime{Commander: cmdr, Env: userEnv(t, nil)}, RepoRoot: r.dir,
		Mode: modeMine, Since: base, Until: "HEAD",
	})
	if !cmdr.fired {
		t.Fatal("the cancel never fired")
	}
	if ref == nil || ref.Code != "canceled" {
		t.Fatalf("refusal = %+v; want canceled", ref)
	}
	if len(cmdr.after) != 0 {
		t.Errorf("commands spawned after the cancel = %v; want none", cmdr.after)
	}
}

type truncatingCommander struct{}

func (truncatingCommander) Run(context.Context, *core.Command) (core.Result, error) {
	return core.Result{StdoutTruncated: true}, nil
}

func TestMineWindowTooLarge(t *testing.T) {
	t.Parallel()
	rt := &core.Runtime{Commander: truncatingCommander{}}
	st := &state{req: &Request{Runtime: rt}, rt: rt, root: t.TempDir()}
	_, ref := st.rangeCommits(t.Context(), "aaaaaaa", "bbbbbbb")
	if ref == nil || ref.Code != "window-too-large" {
		t.Fatalf("refusal = %+v; want window-too-large", ref)
	}
	if !strings.Contains(ref.Message, "narrow --since") {
		t.Errorf("message = %q; want it to name --since", ref.Message)
	}
}

type cancelingCommander struct {
	cancel context.CancelFunc
	err    error
}

func (c cancelingCommander) Run(context.Context, *core.Command) (core.Result, error) {
	c.cancel()
	return core.Result{ExitCode: 137, Stderr: "killed\n"}, c.err
}

func TestGitFailureReportsCancel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		err  error
		name string
	}{
		{name: "exit"},
		{name: "spawn", err: errors.New("signal: killed")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			rt := &core.Runtime{Commander: cancelingCommander{cancel: cancel, err: tc.err}}
			st := &state{req: &Request{Runtime: rt}, rt: rt, root: t.TempDir()}
			_, ref := st.parents(ctx, "abcdef0")
			if ref == nil || ref.Code != "canceled" {
				t.Fatalf("refusal = %+v; want canceled", ref)
			}
		})
	}
}

func (*cancelAfter) SimulatesProcesses() bool { return true }
