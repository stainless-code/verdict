package run

import (
	"slices"
	"strings"
	"testing"
)

func TestReviewWarnsThatProcessEnvironmentsAreReadable(t *testing.T) {
	requireReviewSandbox(t)
	const value = "ghp_0123456789abcdefSECRET"
	const warning = "sandbox-exec cannot hide other processes' environments from claude (macOS kern.procargs2), " +
		"and verdict's own environment carries GH_TOKEN — a prompt-injected diff that gets it to run code could " +
		"send out what any of your processes holds: unset them before reviewing a hostile PR, or review in a " +
		"Linux VM (https://github.com/stainless-code/verdict/blob/main/docs/sandbox-limits.md#macos-other-processes-environments)"
	for _, tc := range []struct {
		name    string
		environ []string
		want    bool
	}{
		{"a token", []string{"GH_TOKEN=" + value}, true},
		{"a token beside the agent's own key", []string{"ANTHROPIC_API_KEY=" + value, "GH_TOKEN=" + value}, true},
		{"the agent's own key", []string{"ANTHROPIC_API_KEY=" + value}, false},
		{"no secret", []string{"EDITOR=vim"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := sandboxRequest(t, "claude", lookEverything)
			req.Environ = append(req.Environ, tc.environ...)
			var want []string
			if tc.want {
				want = []string{warning}
			}
			assertProcessEnvWarnings(t, runBoxed(t, req).Warnings, want)
		})
	}
}

func assertProcessEnvWarnings(t *testing.T, warnings, want []string) {
	t.Helper()
	if strings.Contains(strings.Join(warnings, "\n"), "ghp_") {
		t.Fatalf("a warning carries a value: %q", warnings)
	}
	got := slices.DeleteFunc(slices.Clone(warnings), func(w string) bool { return !strings.Contains(w, "kern.procargs2") })
	if !slices.Equal(got, want) {
		t.Errorf("process environment warnings = %q, want %q", got, want)
	}
}
