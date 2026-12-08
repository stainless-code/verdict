package loop

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	loopcore "github.com/stainless-code/verdict/internal/core/loop"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testenv"
)

// newRunner builds the runner one call renders through.
func newRunner(jsonMode bool) (*cli.Runner, *bytes.Buffer, *bytes.Buffer) {
	out, diag := &bytes.Buffer{}, &bytes.Buffer{}
	r := &cli.Runner{
		Out: out, Human: out, Diag: diag, Cmd: verb,
		Effective: cli.Defaults(), JSONMode: jsonMode, Now: time.Now,
	}
	return r, out, diag
}

// request is a loop invocation against a scratch checkout with an empty
// HOME, so no operator prefs leak in.
func request(t *testing.T) readcommon.Request {
	t.Helper()
	home, root := t.TempDir(), t.TempDir()
	return readcommon.Request{
		Runtime: &core.Runtime{Env: map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config")}},
		Repo:    "acme/app", Root: &root, RepoRoot: t.TempDir(),
	}
}

func TestParseFlagsSurface(t *testing.T) {
	t.Parallel()
	r, _, _ := newRunner(false)
	f, code, done := parseFlags(r, []string{
		"--agent=codex", "--max-rounds", "5", "--max-cost-usd=2.5", "--timeout", "15m",
		"--output", "out", "--fix-prompt=fix.md", "--print", "--sandbox", "--max-severity", "critical",
		"--", "--model", "o3", "--json", "--agent",
	})
	want := flags{
		agent: "codex", maxRounds: "5", maxCost: "2.5", timeout: "15m",
		output: "out", fixPrompt: "fix.md", print: true, sandbox: true, severity: "critical",
		pass: []string{"--model", "o3", "--json", "--agent"},
	}
	// Everything after `--` is the agent's verbatim, loop's own flags included.
	if done || code != 0 || fmt.Sprintf("%#v", f) != fmt.Sprintf("%#v", want) {
		t.Fatalf("parse = %+v (code %d, done %v), want %+v", f, code, done, want)
	}
	f, _, _ = parseFlags(r, []string{"--agent", "claude", "--timeout=90"})
	if f.timeout != "90" {
		t.Errorf("--timeout=90 parsed %+v, want timeout 90", f)
	}
	f, _, _ = parseFlags(r, []string{"--agent", "claude"})
	if f.maxRounds != "3" || f.timeout != "600s" {
		t.Errorf("defaults = %+v, want 3 rounds and 600s", f)
	}
}

// TestParseFlagsUsage proves every malformed invocation is a usage error (exit
// 2) naming what was wrong, before anything runs.
func TestParseFlagsUsage(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		want string
		args []string
	}{
		"no agent":     {args: nil, want: "--agent needs a value"},
		"lost value":   {args: []string{"--agent", "--print"}, want: "--agent needs a value"},
		"empty inline": {args: []string{"--agent="}, want: "--agent needs a value"},
		"unknown flag": {args: []string{"--agent", "claude", "--rounds", "2"}, want: "unknown flag '--rounds' for loop"},
		"budget is run's depth flag, not loop's": {
			args: []string{"--agent", "claude", "--budget", "600s"},
			want: "unknown flag '--budget' for loop",
		},
		"budget inline": {
			args: []string{"--agent", "claude", "--budget=600s"},
			want: "unknown flag '--budget=600s' for loop",
		},
		"lost timeout": {args: []string{"--agent", "claude", "--timeout"}, want: "--timeout needs a value"},
		"extra operand": {
			args: []string{"--agent", "claude", "42"},
			want: "loop takes one <owner/repo> positional; unexpected '42'",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, _, diag := newRunner(false)
			_, code, done := parseFlags(r, tc.args)
			if !done || code != cli.ExitUsage || !strings.Contains(diag.String(), tc.want) {
				t.Fatalf("code %d done %v diag %q, want usage naming %q", code, done, diag.String(), tc.want)
			}
		})
	}
}

// TestRunRefusesBadLimits proves a well-formed flag with a value no loop can
// honor is a typed bad-flags refusal (exit 1), with nothing written.
func TestRunRefusesBadLimits(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{
		"rounds":              {"--agent", "claude", "--max-rounds", "0"},
		"rounds pad":          {"--agent", "claude", "--max-rounds", "03"},
		"timeout":             {"--agent", "claude", "--timeout", "soon"},
		"cost":                {"--agent", "claude", "--max-cost-usd", "-2"},
		"prompt":              {"--agent", "claude", "--fix-prompt", "/no/such/file.md"},
		"sandboxes":           {"--agent", "claude", "--sandbox", "--sandbox-network-only"},
		"opt-outs":            {"--agent", "claude", "--no-sandbox", "--sandbox-network-only"},
		"confirm and opt out": {"--agent", "claude", "--sandbox", "--no-sandbox"},
		"tool set":            {"--agent", "claude", "--", "--tools", "Bash"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertBadFlags(t, args)
		})
	}
}

// assertBadFlags proves one invocation refuses bad-flags at exit 1 with an
// error envelope and nothing written under the checkout.
func assertBadFlags(t *testing.T, args []string) {
	t.Helper()
	r, out, _ := newRunner(true)
	req := request(t)
	if code := Run(t.Context(), r, args, req); code != cli.ExitRefused {
		t.Fatalf("exit = %d, want %d", code, cli.ExitRefused)
	}
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil || env.Error.Code != "bad-flags" {
		t.Fatalf("envelope %q (err %v), want error bad-flags", out.String(), err)
	}
	if _, err := os.Stat(filepath.Join(req.RepoRoot, ".verdict")); err == nil {
		t.Error("a refused loop wrote under the checkout")
	}
}

func TestParseTimeout(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]time.Duration{"600": 600 * time.Second, "600s": 600 * time.Second, "10m": 10 * time.Minute} {
		if got, ref := parseTimeout(raw); ref != nil || got != want {
			t.Errorf("parseTimeout(%q) = %v, %v; want %v", raw, got, ref, want)
		}
	}
}

func TestParseTimeoutRefuses(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"0", "-5s", "0s", "ten"} {
		if _, ref := parseTimeout(raw); ref == nil || !strings.HasPrefix(ref.Message, "--timeout must be a positive duration") {
			t.Errorf("parseTimeout(%q) = %v, want a refusal naming --timeout", raw, ref)
		}
	}
}

// TestRunPrintRendersThePlan proves --print exits 0, writes nothing, and lists
// every step under its round with the fix prompt the operator supplied. It
// stays serial: the plan is checked against the process environment, which
// has to be cleared of the caller's agent variables.
func TestRunPrintRendersThePlan(t *testing.T) {
	testenv.ClearAgentEnv(t)
	req := request(t)
	prompt := filepath.Join(t.TempDir(), "fix.md")
	if err := os.WriteFile(prompt, []byte("Only fix the security findings."), 0o600); err != nil {
		t.Fatal(err)
	}
	r, out, _ := newRunner(false)
	args := []string{"--agent", "claude", "--max-rounds", "2", "--fix-prompt", prompt, "--print"}
	if code := Run(t.Context(), r, args, req); code != cli.ExitOK {
		t.Fatalf("exit = %d, want 0", code)
	}
	got := out.String()
	for _, want := range []string{
		"round 1:\n  fetch   verdict fetch-local acme/app loop-",
		"  record  verdict record acme/app local-loop-",
		"  fix     (when the gate fails) claude -p --output-format json --permission-mode acceptEdits " +
			"--disallowedTools=Bash,PowerShell 'Only fix the security findings.\n\nRound 1 of at most 2.",
		"  gate    verdict gate acme/app local-loop-",
		" --max-severity important --coverage require --live skip\n",
		"  review  verdict run acme/app local-loop-",
		"  verify  (when the fix declares patch.json verifyCmd) verdict verify acme/app local-loop-",
		"round 2:\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("print output lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "  fix ") != 1 {
		t.Errorf("print output plans %d fixes, want 1 (none after the last round):\n%s", strings.Count(got, "  fix "), got)
	}
	if _, err := os.Stat(filepath.Join(req.RepoRoot, ".verdict")); err == nil {
		t.Error("--print wrote under the checkout")
	}
}

func TestExitFor(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		data loopcore.Data
		want int
	}{
		{loopcore.Data{Stop: loopcore.StopPass, Passed: true}, cli.ExitOK},
		{loopcore.Data{Stop: loopcore.StopPlanned}, cli.ExitOK},
		{loopcore.Data{Stop: loopcore.StopMaxRounds}, cli.ExitRefused},
		{loopcore.Data{Stop: loopcore.StopAgentFailed, Refusal: &loopcore.Refusal{Code: "agent-failed"}}, cli.ExitRefused},
		{loopcore.Data{Stop: loopcore.StopRefused, Refusal: &loopcore.Refusal{Code: "canceled"}}, cli.ExitBroke},
		// A deadline that canceled a phase is the timeout, not a ^C.
		{loopcore.Data{Stop: loopcore.StopTimeout, Refusal: &loopcore.Refusal{Code: "canceled"}}, cli.ExitRefused},
	} {
		if got := exitFor(&tc.data); got != tc.want {
			t.Errorf("exitFor(%s) = %d, want %d", tc.data.Stop, got, tc.want)
		}
	}
}

// TestRunPrintCarriesTheReviewOptIns proves the loop hands its review step
// each opt-in you typed, and none you did not.
func TestRunPrintCarriesTheReviewOptIns(t *testing.T) {
	testenv.ClearAgentEnv(t)
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{args: []string{"--agent", "claude", "--print"}},
		{args: []string{"--agent", "claude", "--allow-agent-shell", "--print"}, want: true},
	} {
		r, out, _ := newRunner(false)
		if code := Run(t.Context(), r, tc.args, request(t)); code != cli.ExitOK {
			t.Fatalf("%q: exit = %d, want 0", tc.args, code)
		}
		if got := strings.Contains(out.String(), " --allow-agent-shell"); got != tc.want {
			t.Errorf("%q: review step carries the opt-in = %v, want %v:\n%s", tc.args, got, tc.want, out)
		}
	}
}
