//go:build unix

package run

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/testkit"
)

func TestRunHintNamesOnlyRunsFlagsAndFiles(t *testing.T) {
	t.Run("agent-failed", checkRunFailedHint)
	t.Run("agent-failed with two finders", checkRunTwoFinderFailedHint)
	t.Run("no-review-artifact", checkRunNoArtifactHint)
	t.Run("repair-exhausted", checkRunRepairExhaustedHint)
}

func TestRunUsageLimitHint(t *testing.T) {
	const limitHint = "hit its usage limit — wait for the reset or re-run with another agent (--agent <name>)"
	tests := []struct {
		name, agent, stdout, stderr, hint string
		flags                             []string
	}{
		{
			name: "claude subscription", agent: "claude",
			stdout: "You've hit your limit · resets 4pm (UTC)\n", hint: limitHint,
		},
		{
			name: "claude weekly", agent: "claude",
			stdout: "You've hit your weekly limit · resets 9pm (Europe/Paris)\n", hint: limitHint,
		},
		{
			name: "claude five hours", agent: "claude",
			stderr: "You've hit your 5-hour limit · resets 7:10am\n", hint: limitHint,
		},
		{
			name: "claude review quoting the weekly limit", agent: "claude",
			stdout: "The page prints this:\nYou've hit your weekly limit · resets 9pm (Europe/Paris)\n", hint: "fix the invocation",
		},
		{
			name: "claude API", agent: "claude",
			stderr: "API Error: 429 {\"type\":\"error\",\"error\":{\"type\":\"rate_limit_error\"}}\n",
			hint:   limitHint,
		},
		{
			name: "codex subscription", agent: "codex",
			stderr: "ERROR: You’ve hit your usage limit. Try again later.\n", hint: limitHint,
		},
		{
			name: "codex HTTP", agent: "codex",
			stderr: "ERROR: unexpected status 429 Too Many Requests: rate limit exceeded\n", hint: limitHint,
		},
		{
			name: "codex HTTP with metadata", agent: "codex",
			stderr: "ERROR: exceeded retry limit, last status: 429 Too Many Requests\nrequest id: fixture\n",
			hint:   limitHint,
		},
		{
			name: "codex HTTP with inline request ID", agent: "codex",
			stderr: "ERROR: exceeded retry limit, last status: 429 Too Many Requests, request id: fixture\n",
			hint:   limitHint,
		},
		{
			name: "codex HTTP unavailable with inline request ID", agent: "codex",
			stderr: "ERROR: exceeded retry limit, last status: 503 Service Unavailable, request id: fixture\n",
			hint:   "fix the invocation",
		},
		{
			name: "codex stream limit", agent: "codex",
			stderr: "ERROR: rate limit exceeded: too many requests\n", hint: limitHint,
		},
		{
			name: "codex quota", agent: "codex",
			stderr: "ERROR: Quota exceeded. Check your plan and billing details.\n", hint: limitHint,
		},
		{
			name: "opencode", agent: "opencode",
			stderr: "\x1b[31mError: \x1b[0m429 Too Many Requests\n", hint: limitHint,
		},
		{
			name: "opencode rate limited", agent: "opencode",
			stderr: "Error: Rate Limited\n", hint: limitHint,
		},
		{
			name: "opencode too many requests", agent: "opencode",
			stderr: "Error: Too Many Requests\n", hint: limitHint,
		},
		{
			name: "pi", agent: "pi",
			stderr: "You have hit your ChatGPT usage limit (plus plan). Try again in ~12 min.\n", hint: limitHint,
		},
		{
			name: "gemini", agent: "gemini",
			stderr: "TerminalQuotaError: You have exhausted your capacity on this model.\n", hint: limitHint,
		},
		{
			name: "gemini headless", agent: "gemini",
			stderr: "An unexpected critical error occurred: You have exhausted your daily quota on this model. (Status: 429)\n",
			hint:   limitHint,
		},
		{
			name: "agy", agent: "agy",
			stderr: "AGY_ERROR: {\"short_error\":\"RESOURCE_EXHAUSTED (code 429): Individual quota reached.\"," +
				"\"status\":\"RESOURCE_EXHAUSTED\",\"error_code\":429,\"code_kind\":\"http\",\"retryable\":true}\n",
			hint:  limitHint,
			flags: []string{"--allow-shell"},
		},
		{name: "ordinary failure", agent: "claude", stderr: "unknown option\n", hint: "fix the invocation"},
		{
			name: "review quoting a diagnostic", agent: "codex",
			stdout: "The changed code returns HTTP 429.\n```\nERROR: unexpected status 429 Too Many Requests: review fixture\n```\n",
			stderr: "failed to write review\n", hint: "fix the invocation",
		},
		{
			name: "diagnostic outside the tail", agent: "codex",
			stderr: "ERROR: You've hit your usage limit.\n" + strings.Repeat("retry output\n", 400) +
				"failed to write review\n", hint: "fix the invocation",
		},
		{
			name: "earlier limit followed by a different failure", agent: "codex",
			stderr: "ERROR: You've hit your usage limit.\nERROR: failed to write review\n", hint: "fix the invocation",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := runFailedDiagnostic(t, newFixture(t), tc.agent, tc.stdout, tc.stderr, tc.flags...)
			if !strings.Contains(out, tc.hint) {
				t.Errorf("want hint containing %q, got %s", tc.hint, out)
			}
		})
	}
}

func TestRunStructuredUsageLimitHint(t *testing.T) {
	tests := []struct {
		name, agent, output string
		limited             bool
	}{
		{
			name: "claude", agent: "claude", limited: true,
			output: `{"type":"result","subtype":"success","is_error":true,"result":"You've hit your session limit · resets 4pm (UTC)"}`,
		},
		{
			name: "claude weekly", agent: "claude", limited: true,
			output: `{"type":"result","subtype":"success","is_error":true,"result":"You've hit your weekly limit · resets 9pm (Europe/Paris)"}`,
		},
		{
			name: "claude review quoting the weekly limit", agent: "claude",
			output: `{"type":"result","subtype":"success","is_error":true,"result":"The page prints:\nYou've hit your weekly limit · resets 9pm"}`,
		},
		{
			name: "codex", agent: "codex", limited: true,
			output: `{"type":"turn.failed","error":{"message":"You’ve hit your usage limit. Try again later."}}`,
		},
		{
			name: "opencode", agent: "opencode", limited: true,
			output: `{"type":"error","error":{"type":"provider","message":"429 Too Many Requests"}}`,
		},
		{
			name: "earlier error event", agent: "codex",
			output: `{"type":"error","message":"You’ve hit your usage limit. Try again later."}` + "\n" +
				`{"type":"turn.failed","error":{"message":"failed to write review"}}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			seedControls(t, f)
			writeFile(t, filepath.Join(f.dir, "PR.json"), `{"headRefOid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`)
			writeFile(t, filepath.Join(f.dir, "procedure.md"), "authoritative procedure")
			out := runFailedDiagnostic(t, f, tc.agent, tc.output+"\n", "", "--finders", "2")
			if got := strings.Contains(out, "hit its usage limit — wait for the reset or re-run with another agent (--agent <name>)"); got != tc.limited {
				t.Errorf("usage limit hint present = %t, want %t:\n%s", got, tc.limited, out)
			}
		})
	}
}

func runFailedDiagnostic(t *testing.T, f *fixture, agent, stdout, stderr string, extra ...string) string {
	t.Helper()
	f.plantAs(t, agent, "diagnostic")
	t.Setenv("FAKE_ARGV", "")
	t.Setenv("FAKE_STDOUT", stdout)
	t.Setenv("FAKE_STDERR", stderr)
	argv := append([]string{"--agent", agent, "--allow-unsandboxed-review", "--allow-agent-shell", "--json"}, extra...)
	code, out, diag := runVerb(t, f, argv...)
	if code != 7 || !strings.Contains(out, `"code": "agent-failed"`) {
		t.Fatalf("exit = %d, want agent failure 7\nstdout: %s\nstderr: %s", code, out, diag)
	}
	return out
}

func checkRunRepairExhaustedHint(t *testing.T) {
	f := newFixture(t)
	f.plant(t, "write")
	src := filepath.Join(f.bin, "review-src.json")
	writeFile(t, src, `{"schema_version":"1"}`)
	t.Setenv("FAKE_REVIEW_SRC", src)
	_, _, diag := runVerb(t, f, "--agent", "claude")
	assertRunHint(t, diag, "byte-identical to round 1")
	if !strings.Contains(diag, "try: fix every error named in error.problems") {
		t.Errorf("not the repair-exhausted line:\n%s", diag)
	}
}

func checkRunFailedHint(t *testing.T) {
	f := newFixture(t)
	f.plant(t, "exit")
	t.Setenv("FAKE_EXIT", "1")
	_, _, diag := runVerb(t, f, "--agent", "claude")
	assertRunHint(t, diag, "claude exited 1", "--", "--agent", "launcher.json")
	assertRecordedTail(t, f.dir)
}

func checkRunTwoFinderFailedHint(t *testing.T) {
	f := twoFinderFixture(t, "exit")
	t.Setenv("FAKE_EXIT", "1")
	_, _, diag := runVerb(t, f, "--finders", "2", "--agent", "claude")
	assertRunHint(t, diag, "every finder failed", "--", "--agent", "launcher.json")
	if !strings.Contains(diag, "under x-finder-N/ when two finders ran") {
		t.Errorf("try: line does not say where two finders record the tail:\n%s", diag)
	}
	assertRecordedTail(t, filepath.Join(f.dir, "x-finder-1"))
	if tail := launcherRecord(t, f.dir)["output_tail"]; tail != nil {
		t.Errorf("the bundle's own launcher.json carries a tail %v; the hint need not name x-finder-N/", tail)
	}
}

func checkRunNoArtifactHint(t *testing.T) {
	f := twoFinderFixture(t, "silent")
	_, _, diag := runVerb(t, f, "--finders", "2", "--agent", "claude")
	assertRunHint(t, diag, "wrote no", "--agent", "--finders", "--print", "review.json")
	code, out, diag := runVerb(t, f, "--finders", "1", "--agent", "claude", "--print")
	if code != cli.ExitOK || !strings.Contains(out, "review.json") {
		t.Errorf("--print --finders 1 = %d, want the rendered command\nstdout: %s\nstderr: %s", code, out, diag)
	}
	if code, out, diag := runVerb(t, f, "--finders", "2", "--agent", "claude", "--print"); code == cli.ExitOK {
		t.Errorf("--print rendered two finders; the hint need not name --finders\nstdout: %s\nstderr: %s", out, diag)
	}
}

func twoFinderFixture(t *testing.T, mode string) *fixture {
	t.Helper()
	f := newFixture(t)
	f.plant(t, mode)
	seedControls(t, f)
	writeFile(t, filepath.Join(f.dir, "PR.json"), `{"headRefOid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`)
	writeFile(t, filepath.Join(f.dir, "procedure.md"), "authoritative procedure")
	return f
}

func assertRunHint(t *testing.T, diag, cause string, names ...string) {
	t.Helper()
	if !strings.Contains(diag, cause) {
		t.Fatalf("refusal does not name %q:\n%s", cause, diag)
	}
	if got := testkit.HintNames(diag); !slices.Equal(got, names) {
		t.Errorf("try: line names %q, want %q\n%s", got, names, diag)
	}
}

func assertRecordedTail(t *testing.T, dir string) {
	t.Helper()
	if tail := jq.StrOf(launcherRecord(t, dir)["output_tail"]); !strings.Contains(tail, "the model refused the request") {
		t.Errorf("%s/launcher.json tail = %q, want the agent's own words", dir, tail)
	}
}
