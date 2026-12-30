package run

import (
	"encoding/json"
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

// The messages are the documented ones, and the two that were reported.
func TestClaudeLimitKnowsEveryWindowAndBudget(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]bool{
		"You've hit your limit · resets 4pm (UTC)":                                      true,
		"You've hit your session limit · resets 3:45pm":                                 true,
		"You've hit your weekly limit · resets 9pm (Europe/Paris)":                      true,
		"You've hit your 5-hour limit · resets 7:10am":                                  true,
		"You've hit your Opus limit · resets 3:45pm":                                    true,
		"You've hit your Fable 5.2 limit · resets Mon 12:00am":                          true,
		"You've hit your monthly spend limit · raise it at https://example.invalid":     true,
		"You've hit your org's monthly spend limit · visit https://example.invalid":     true,
		"You've hit your individual usage limit":                                        true,
		"You've hit your individual usage limit · ask your admin for a higher limit":    true,
		"You've hit your team's shared budget · ask your admin to raise it":             true,
		"You've used 85% of your weekly limit · resets 3:45pm":                          false,
		"You've hit your weekly limit":                                                  true,
		"You've hit your weekly limits · resets 9pm":                                    false,
		"You've hit your stride with the rate limit · nice work":                        false,
		"You've hit your target, and the text says weekly limit · resets 9pm":           false,
		"The banner reads: You've hit your weekly limit · resets 9pm":                   false,
		"You've hit your  limit · resets 9pm":                                           false,
		"API Error: Server is temporarily limiting requests (not your usage limit)":     false,
		"Context limit reached · /compact or /clear to continue":                        false,
		"API Error: 429 {\"type\":\"error\",\"error\":{\"type\":\"rate_limit_error\"}}": true,
	} {
		if got := claudeLimit(line); got != want {
			t.Errorf("claudeLimit(%q) = %v, want %v", line, got, want)
		}
	}
}

// Only what the agent ends with says why it stopped. A review may quote the
// message, and an earlier one may be over by the end.
func TestClaudeLimitCountsAsTheLastWordAlone(t *testing.T) {
	t.Parallel()
	const limit = "You've hit your weekly limit · resets 9pm (Europe/Paris)"
	result := func(text string, failed bool) string {
		raw, err := json.Marshal(map[string]any{"type": "result", "is_error": failed, "result": text})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw) + "\n"
	}
	for _, tc := range []struct {
		name       string
		res        core.Result
		structured bool
		want       bool
	}{
		{name: "printed", res: core.Result{Stdout: limit + "\n"}, want: true},
		{name: "last on stderr", res: core.Result{Stderr: "retrying\n" + limit + "\n"}, want: true},
		{name: "as the result", structured: true, res: core.Result{Stdout: result(limit, true)}, want: true},
		{name: "quoted in a review", res: core.Result{Stdout: "The page says:\n" + limit + "\n"}},
		{name: "quoted last, by a review that worked", structured: true, res: core.Result{Stdout: result(limit, false)}},
		{name: "quoted in a result that failed otherwise", structured: true, res: core.Result{Stdout: result("It prints:\n"+limit, true)}},
		{name: "followed by another failure", res: core.Result{Stderr: limit + "\nfailed to write review\n"}},
	} {
		if got := agentUsageLimited(nameClaude, tc.structured, &tc.res); got != tc.want {
			t.Errorf("%s: usage limit = %v, want %v", tc.name, got, tc.want)
		}
	}
}
