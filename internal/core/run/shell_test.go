package run

import (
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
)

const warnedShell = "--allow-agent-shell: agent '"

// TestAllowAgentShellRunsTheRowAndSaysSo proves the opt-in launches a refused
// row with a warning naming what the diff can now do.
func TestAllowAgentShellRunsTheRowAndSaysSo(t *testing.T) {
	t.Parallel()
	req, cmdr := sandboxRequest(t, "codex", lookEverything)
	req.AllowAgentShell = true
	resp := runBoxed(t, req)
	assertWarned(t, resp.Warnings, warnedShell+"codex' runs the commands its model writes in a sandbox, which "+
		"confines them and does not deny them — a prompt-injected diff can make it run commands")
	if cmdr.calls != 1 {
		t.Errorf("codex ran %d time(s), want once", cmdr.calls)
	}
}

// TestAllowAgentShellKeepsEveryDenial proves the opt-in accepts the shell a
// row cannot deny and drops nothing it can.
func TestAllowAgentShellKeepsEveryDenial(t *testing.T) {
	t.Parallel()
	root := confinedRoot(t)
	agent := &probingAgent{
		act:   func(cmd *core.Command) { inView(t, cmd, viewReview, reviewDoc) },
		match: "--dangerously-allow-all-tool-calls",
	}
	req := request(root, agent)
	req.Agent, req.AllowAgentShell, req.AllowAgentTooling = "cortex", true, true
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("refused: %v", ref)
	}
	if argv := strings.Join(agent.launches()[0].Argv, " "); !strings.Contains(argv, "--disallowed-tools Bash") {
		t.Errorf("argv = %q lacks cortex's denial", argv)
	}
	assertWarned(t, resp.Warnings, warnedShell+"cortex' gives its model a shell")
}

// TestAllowAgentShellSaysNothingForADeniedShell proves the flag changes
// nothing about a row that denies its shell.
func TestAllowAgentShellSaysNothingForADeniedShell(t *testing.T) {
	t.Parallel()
	root := confinedRoot(t)
	agent := &probingAgent{act: func(cmd *core.Command) { inView(t, cmd, viewReview, reviewDoc) }}
	req := request(root, agent)
	req.AllowAgentShell = true
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("refused: %v", ref)
	}
	if argv := agent.launches()[0].Argv; !slices.Contains(argv, "--disallowedTools=Bash,PowerShell,LSP") {
		t.Errorf("argv = %q lacks claude's denial", argv)
	}
	if slices.ContainsFunc(resp.Warnings, func(w string) bool { return strings.Contains(w, warnedShell) }) {
		t.Errorf("warnings = %q", resp.Warnings)
	}
}

// TestSettingsAgentThatDeclaresNoShellNeedsOnlyTheToolingOptIn proves the
// declaration answers the shell question and nothing else.
func TestSettingsAgentThatDeclaresNoShellNeedsOnlyTheToolingOptIn(t *testing.T) {
	t.Parallel()
	def := operatorDef("local")
	def.Shell = "none"
	root := confinedRoot(t)
	agent := &probingAgent{act: func(cmd *core.Command) { inView(t, cmd, viewReview, reviewDoc) }}
	req := request(root, agent)
	req.Agent = "local"
	if _, ref := WithAgents(t.Context(), req, []config.PersonalAgent{def}); ref == nil || ref.Code != "agent-runs-code" {
		t.Fatalf("refusal = %v, want the tooling gate", ref)
	}
	req.AllowAgentTooling = true
	if _, ref := WithAgents(t.Context(), req, []config.PersonalAgent{def}); ref != nil {
		t.Fatalf("refused: %v", ref)
	}
	if n := len(agent.launches()); n != 1 {
		t.Errorf("launches = %d, want one", n)
	}
}

// TestAllowShellLeavesTheShellSettingsAlone proves --allow-shell hands the
// shell back: the operator's settings reach the CLI as they were.
func TestAllowShellLeavesTheShellSettingsAlone(t *testing.T) {
	t.Parallel()
	have := `OPENCODE_CONFIG_CONTENT={"default_agent":"mine"}`
	env := toolingRun(t, "opencode", "", have, true).launches()[0].Env
	if !slices.Contains(env, have) {
		t.Errorf("env lacks %q", have)
	}
}

// TestRenderStartsNothingAndRefusesNothing proves --print needs no opt-in.
func TestRenderStartsNothingAndRefusesNothing(t *testing.T) {
	t.Parallel()
	req, cmdr := sandboxRequest(t, "codex", lookEverything)
	req.Print = true
	resp := runBoxed(t, req)
	if cmdr.calls != 0 || cmdr.probes != 0 {
		t.Errorf("a render ran %d agent(s) and %d probe(s)", cmdr.calls, cmdr.probes)
	}
	want := "self-sandboxed"
	if runtime.GOOS == "linux" {
		want = "sandboxed"
	}
	if resp.Data.Sandbox == nil || resp.Data.Sandbox.Posture != want {
		t.Errorf("rendered posture = %+v, want %s", resp.Data.Sandbox, want)
	}
}

// TestLinuxKeepsCodexsOwnSandboxOnlyOnTheOptOut proves the opt-out is the one
// way codex reviews outside verdict's sandbox on Linux, and that it says what
// that leaves readable.
func TestLinuxKeepsCodexsOwnSandboxOnlyOnTheOptOut(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("macOS keeps codex's own sandbox either way")
	}
	t.Run("opt-out", func(t *testing.T) {
		t.Parallel()
		req, cmdr := sandboxRequest(t, "codex", lookEverything)
		req.AllowAgentShell, req.AllowUnsandboxedReview = true, true
		resp := runBoxed(t, req)
		assertPosture(t, resp, "none", "self-sandboxed")
		assertUnwrapped(t, cmdr, "codex")
		assertWarned(t, resp.Warnings, "--allow-unsandboxed-review: codex runs in its own sandbox "+
			"(--sandbox workspace-write ")
		assertWarned(t, resp.Warnings, "your kernel keyrings")
	})
	t.Run("no bubblewrap", func(t *testing.T) {
		t.Parallel()
		req, cmdr := sandboxRequest(t, "codex", lookNoSandbox)
		req.AllowAgentShell = true
		_, ref := Run(t.Context(), req)
		assertUnavailable(t, ref, "to review in its own sandbox instead")
		if cmdr.calls != 0 {
			t.Errorf("codex ran %d time(s) after the refusal", cmdr.calls)
		}
	})
	t.Run("no bubblewrap, your own sandbox flags", func(t *testing.T) {
		t.Parallel()
		assertOwnedOptOutKeepsNoSandbox(t)
	})
}

// assertOwnedOptOutKeepsNoSandbox holds the refusal's remedy to what the retry
// gets: with flags of your own deciding codex's sandbox, the opt-out leaves it
// none of verdict's choosing.
func assertOwnedOptOutKeepsNoSandbox(t *testing.T) {
	t.Helper()
	pass := []string{"--sandbox", "danger-full-access"}
	req, _ := sandboxRequest(t, "codex", lookNoSandbox)
	req.AllowAgentShell, req.PassThrough = true, pass
	_, ref := Run(t.Context(), req)
	assertUnavailable(t, ref, "--allow-unsandboxed-review to review without the sandbox")
	if strings.Contains(ref.Message, "its own sandbox instead") {
		t.Errorf("refusal promises codex's own sandbox, which the retry does not keep: %s", ref.Message)
	}
	retry, _ := sandboxRequest(t, "codex", lookNoSandbox)
	retry.AllowAgentShell, retry.AllowUnsandboxedReview, retry.PassThrough = true, true, pass
	assertPosture(t, runBoxed(t, retry), "none", "unsandboxed")
}

// TestLinuxWarnsAnOperatorsSandboxNestedInVerdicts proves arguments that can
// turn codex's sandbox back on say that it fails inside verdict's, and that
// arguments which cannot stay quiet.
func TestLinuxWarnsAnOperatorsSandboxNestedInVerdicts(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("macOS warns of its own nesting")
	}
	for _, tc := range []struct {
		pass []string
		warn bool
	}{
		{pass: []string{"--sandbox", "workspace-write"}, warn: true},
		{pass: []string{"-c", "sandbox_mode=read-only"}, warn: true},
		{pass: []string{"--sandbox", "danger-full-access"}},
		{pass: []string{"-c", "model=gpt-5"}},
		{},
	} {
		t.Run(strings.Join(tc.pass, " "), func(t *testing.T) {
			t.Parallel()
			assertNestingWarned(t, tc.pass, tc.warn)
		})
	}
}

// assertNestingWarned runs codex with the arguments and fails unless the
// nesting warning shows exactly when want says so.
func assertNestingWarned(t *testing.T, pass []string, want bool) {
	t.Helper()
	req, _ := sandboxRequest(t, "codex", lookEverything)
	req.PassThrough = pass
	resp := runBoxed(t, req)
	warned := slices.ContainsFunc(resp.Warnings, func(w string) bool {
		return strings.Contains(w, "its own fails nested in it")
	})
	if warned != want {
		t.Errorf("warned = %t, want %t: %q", warned, want, resp.Warnings)
	}
}
