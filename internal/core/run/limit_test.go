package run

import (
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

const codexLimitEvent = `{"type":"error","message":"You've hit your usage limit."}`

func TestCodexUsageLimitWithOperatorJSON(t *testing.T) {
	t.Parallel()
	cmdr := &scripted{res: core.Result{ExitCode: 7, Stdout: codexLimitEvent + "\n"}}
	req := request(fixtureRoot(t), cmdr)
	req.Agent, req.AllowAgentShell = "codex", true
	req.MeasureSpend = true
	req.PassThrough = []string{"--json"}

	resp, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != "agent-failed" || !ref.AgentUsageLimited || resp == nil || resp.Exit != 7 {
		t.Fatalf("run = %+v, %v, want agent-failed with a usage limit and exit 7", resp, ref)
	}
	if cmdr.cmd == nil || !slices.Contains(cmdr.cmd.Argv, "--json") {
		t.Fatalf("launch = %+v, want the operator's --json", cmdr.cmd)
	}
}

// TestUsageLimitTrimsTheNoticeBeforeClassifying proves the classifier
// drops the capture's truncation notice before it looks for the limit
// event: an event filling the diagnostic tail exactly is found only
// because the notice after it does not push its head out of the tail.
func TestUsageLimitTrimsTheNoticeBeforeClassifying(t *testing.T) {
	t.Parallel()
	const notice = "\n[verdict: output truncated at 1048576 bytes; kept the last 1048576 bytes]\n"
	event := strings.TrimSuffix(codexLimitEvent, "}") + `,"detail":"`
	event += strings.Repeat("x", 4000-len(event)-len("\"}\n")) + "\"}\n"
	res := core.Result{
		Stdout:          strings.Repeat("x", 1048576-1-len(event)) + "\n" + event + notice,
		StdoutTruncated: true,
	}
	if !agentUsageLimited("codex", true, &res) {
		t.Error("usage limit = false, want the event at the end of the kept bytes classified as a limit")
	}
}

func TestStructuredLimitKeepsDiagnosticTailBeforeTruncationNotice(t *testing.T) {
	t.Parallel()
	const notice = "\n[verdict: output truncated at 1048576 bytes; kept the last 1048576 bytes]\n"
	for _, tc := range []struct {
		name string
		size int
		want bool
	}{
		{name: "event fits before notice", size: 3950, want: true},
		{name: "event fills diagnostic tail", size: 4000, want: true},
		{name: "event outside diagnostic tail", size: 4001, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			event := strings.TrimSuffix(codexLimitEvent, "}") + `,"detail":"`
			event += strings.Repeat("x", tc.size-len(event)-len("\"}\n")) + "\"}\n"
			res := core.Result{
				Stdout:          strings.Repeat("x", 1048576-1-len(event)) + "\n" + event + notice,
				StdoutTruncated: true,
			}
			if got := agentUsageLimited("codex", true, &res); got != tc.want {
				t.Errorf("usage limit for %d-byte event = %v, want %v", tc.size, got, tc.want)
			}
		})
	}
}
