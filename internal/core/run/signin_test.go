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

func TestSandboxedFailureHintsAtUnverifiedSignIn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		agent   string
		optOut  bool
		verbOpt bool
		sandbox bool
		want    bool
	}{
		{name: "unverified row", agent: "adal", verbOpt: true, sandbox: true, want: true},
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
			assertSignInHint(t, ref, tc.want)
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
	assertSignInHint(t, ref, false)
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

// assertSignInHint also holds that the hint offers no launch without the
// sandbox: an agent can fail because of the change under review.
func assertSignInHint(t *testing.T, ref *core.RefusalError, want bool) {
	t.Helper()
	if got := strings.Contains(ref.Message, unverifiedSignInHint); got != want {
		t.Fatalf("hint = %t, want %t in %q", got, want, ref.Message)
	}
	if got := strings.Contains(ref.Message, "verified there: claude, codex, opencode, pi"); got != want {
		t.Errorf("the safe way = %t, want %t in %q", got, want, ref.Message)
	}
	if strings.Contains(ref.Message, flagAllowUnsandboxed) {
		t.Errorf("%q offers to go without the sandbox", ref.Message)
	}
}
