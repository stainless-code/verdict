package run

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

// unverifiedSignInHint is the sentence a failed launch inside verdict's review
// sandbox appends for a row whose sandboxed sign-in no one has run live.
const unverifiedSignInHint = "sign-in hasn't been verified inside verdict's review sandbox, " +
	"which may hide its login"

// TestSandboxedFailureHintsAtUnverifiedSignIn proves a non-zero agent exit
// inside verdict's sandbox appends the sign-in hint for an unverified row, and
// that a verified row and an unsandboxed launch keep the refusal as it was.
func TestSandboxedFailureHintsAtUnverifiedSignIn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		agent  string
		optOut bool
		want   bool
	}{
		{name: "unverified row", agent: "adal", want: true},
		{name: "verified row", agent: "pi"},
		{name: "unsandboxed launch", agent: "adal", optOut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertSignInHint(t, failedSandboxedLaunch(t, tc.agent, tc.optOut), tc.want)
		})
	}
}

// failedSandboxedLaunch runs a one-finder launch whose agent exits non-zero,
// on a host whose OS sandbox is present, and returns its refusal.
func failedSandboxedLaunch(t *testing.T, agent string, optOut bool) *core.RefusalError {
	t.Helper()
	req, cmdr := sandboxRequest(t, agent, lookEverything)
	req.AllowUnsandboxedReview = optOut
	cmdr.res = core.Result{ExitCode: 1, Stderr: "not signed in"}
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != codeAgentFailed {
		t.Fatalf("refusal = %v, want %s", ref, codeAgentFailed)
	}
	return ref
}

// assertSignInHint checks the hint's presence and, when it is due, that it
// names the opt-out that reruns the launch outside the sandbox.
func assertSignInHint(t *testing.T, ref *core.RefusalError, want bool) {
	t.Helper()
	if got := strings.Contains(ref.Message, unverifiedSignInHint); got != want {
		t.Fatalf("hint = %t, want %t in %q", got, want, ref.Message)
	}
	if want && !strings.Contains(ref.Message, flagAllowUnsandboxed) {
		t.Errorf("hint names no opt-out: %q", ref.Message)
	}
}
