package backtest

import (
	"bytes"
	"context"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
)

func TestMineResolvesAmbiguousRef(t *testing.T) {
	t.Parallel()
	b, _ := newMergedFixRepo(t)
	b.r.git("branch", "amb", b.base)
	b.r.git("tag", "amb", b.base)
	data := runMine(t, b.r, "amb")
	if data.Since.SHA != b.base {
		t.Errorf("since sha = %s; want %s", data.Since.SHA, b.base)
	}
	if len(data.Mine.Candidates) != 1 {
		t.Errorf("candidates = %d; want 1", len(data.Mine.Candidates))
	}
}

type noisyCommander struct{ inner core.Commander }

func (c noisyCommander) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	res, err := c.inner.Run(ctx, cmd)
	res.Stderr = "warning: refname 'amb' is ambiguous.\nhint: noise\n" + res.Stderr
	return res, err
}

func TestMineStderrNoiseDoesNotCorruptParses(t *testing.T) {
	t.Parallel()
	b, _ := newMergedFixRepo(t)
	_, clean := mineRun(t, b.r, b.base, nil)
	resp, ref := Run(t.Context(), &Request{
		Runtime: &core.Runtime{
			Commander: noisyCommander{inner: coreexec.Runner{MissingTool: true}},
			Env:       userEnv(t, nil),
		},
		RepoRoot: b.r.dir, Mode: modeMine, Since: b.base, Until: "HEAD",
	})
	if ref != nil {
		t.Fatalf("refusal %s: %s", ref.Code, ref.Message)
	}
	if got := readMine(t, b.r, resp.Data.Run); !bytes.Equal(clean, got) {
		t.Errorf("mine.json differs with stderr noise:\n%s\n---\n%s", clean, got)
	}
}

func (noisyCommander) SimulatesProcesses() bool { return true }
