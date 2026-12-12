package run

import (
	"runtime"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
)

const unverifiedSignInHint = "sign-in hasn't been verified inside verdict's review sandbox, " +
	"which may hide its login"

const optOutRisk = "(the agent can then read your credentials)"

func TestSandboxedFailureHintsAtUnverifiedSignIn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		agent   string
		optOut  bool
		verbOpt bool
		sandbox bool
		want    bool
		naming  bool
	}{
		{name: "unverified row", agent: "adal", verbOpt: true, sandbox: true, want: true, naming: true},
		{name: "verified row", agent: "pi", verbOpt: true, sandbox: true},
		{name: "unsandboxed launch", agent: "adal", optOut: true, verbOpt: true},
		{name: "verb without the opt-out", agent: "adal", sandbox: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.sandbox && runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
				t.Skipf("%s has no review sandbox to wrap a launch", runtime.GOOS)
			}
			ref := failedLaunch(t, tc.agent, tc.optOut, tc.verbOpt)
			assertSignInHint(t, ref, tc.want, tc.naming)
		})
	}
}

func TestDispatchKeepsSignInHintQuiet(t *testing.T) {
	t.Parallel()
	req := request(t.TempDir(), &scripted{res: core.Result{ExitCode: 1, Stderr: "HTTP 429"}})
	req.Agent = "adal"
	_, ref := Dispatch(t.Context(), req, nil, "fix")
	if ref == nil || ref.Code != codeAgentFailed {
		t.Fatalf("refusal = %v, want %s", ref, codeAgentFailed)
	}
	assertSignInHint(t, ref, false, false)
}

func failedLaunch(t *testing.T, agent string, optOut, verbOpt bool) *core.RefusalError {
	t.Helper()
	req, cmdr := sandboxRequest(t, agent, lookEverything)
	var rows []config.PersonalAgent
	if runtime.GOOS == "linux" && agent == "adal" && !optOut {
		req.Agent = "mine"
		rows = []config.PersonalAgent{{Name: "mine", Binary: "mine", EgressHosts: []string{"api.example.com"}}}
	}
	req.AllowUnsandboxedReview = optOut
	req.UnsandboxedOptOut = verbOpt
	optIn(req)
	cmdr.res = core.Result{ExitCode: 1, Stderr: "not signed in"}
	_, ref := WithAgents(t.Context(), req, rows)
	if ref == nil || ref.Code != codeAgentFailed {
		t.Fatalf("refusal = %v, want %s", ref, codeAgentFailed)
	}
	return ref
}

func assertSignInHint(t *testing.T, ref *core.RefusalError, want, naming bool) {
	t.Helper()
	if got := strings.Contains(ref.Message, unverifiedSignInHint); got != want {
		t.Fatalf("hint = %t, want %t in %q", got, want, ref.Message)
	}
	for _, text := range []string{flagAllowUnsandboxed, optOutRisk} {
		if got := strings.Contains(ref.Message, text); got != naming {
			t.Fatalf("%q = %t, want %t in %q", text, got, naming, ref.Message)
		}
	}
}
