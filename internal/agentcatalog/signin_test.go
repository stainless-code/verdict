package agentcatalog

import (
	"slices"
	"testing"
)

// TestSandboxSignInVerifiedRows pins, literally, the rows whose sign-in has
// been run live inside verdict's review sandbox. Every other row's failed
// sandboxed launch names the sandbox as a possible cause, so widening this set
// on documentation alone would silence that hint for a login nobody ran.
func TestSandboxSignInVerifiedRows(t *testing.T) {
	t.Parallel()
	var got []string
	for _, agent := range All() {
		if agent.Launch != nil && agent.Launch.SandboxSignIn == SignInVerified {
			got = append(got, agent.Name)
		}
	}
	want := []string{"claude", "codex", "opencode", "pi"}
	if !slices.Equal(got, want) {
		t.Errorf("verified rows = %q, want %q", got, want)
	}
}
