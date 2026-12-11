package democore

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

type hugePullHost struct{ scriptCmd }

func (h *hugePullHost) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	switch {
	case cmd.Argv[0] != "curl":
		return failResult("not logged in"), nil
	case slices.ContainsFunc(cmd.Argv, func(arg string) bool { return strings.Contains(arg, ".diff") }):
		return failResult("HTTP 406: this diff is too large to be rendered"), nil
	}
	return core.Result{Stdout: "{}"}, nil
}

func TestRunUpstreamRefusalNamesNoRangeFlag(t *testing.T) {
	t.Parallel()
	env := newDemoEnv(t, "https://github.com/acme/app/pull/7", "claude", "claude", "curl")
	env.req.Commander = &hugePullHost{scriptCmd{t: t, look: lookTool("claude", "curl")}}
	_, ref := Run(t.Context(), env.req)
	if ref == nil || ref.Code != "upstream-diff-too-large" {
		t.Fatalf("ref = %v, want upstream-diff-too-large", ref)
	}
	if !strings.Contains(ref.Message, "host will not render it") || strings.Contains(ref.Message, "--") {
		t.Errorf("message = %q, want the host's refusal and no flag", ref.Message)
	}
}
