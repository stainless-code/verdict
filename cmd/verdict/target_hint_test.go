package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit"
)

// TestTargetHintsNameOnlyTheVerbsArguments holds the front door's target
// refusals against the verb that was typed: only drain, of the launching verbs
// that reach them, takes --provider, and loop takes no <pr>.
func TestTargetHintsNameOnlyTheVerbsArguments(t *testing.T) {
	const badRoute = "https://github.com/acme/app/issues/7"
	const unknownHost = "https://git.example.invalid/acme/app/pull/7"
	outsideACheckout(t)
	for _, tc := range []struct {
		verb  string
		url   string
		takes string
		names []string
	}{
		{verb: "run", url: badRoute, takes: "<pr|local-name>"},
		{verb: "run", url: unknownHost, takes: "<pr|local-name>"},
		{verb: "loop", url: badRoute, takes: "<owner/repo>"},
		{verb: "loop", url: unknownHost, takes: "<owner/repo>"},
		{verb: "loop", takes: "<owner/repo>"},
		{verb: "drain", url: badRoute, takes: "<owner/repo> <pr>", names: []string{"--provider"}},
	} {
		args := []string{tc.verb, tc.url, "--agent", "claude"}
		if tc.url == "" {
			args = slices.Delete(args, 1, 2)
		}
		checkTargetHint(t, args, tc.takes, tc.names)
	}
}

// TestThreadsResolveIsNeverOfferedProvider holds `threads resolve`, which
// takes no --provider, against the shared `threads` hint: neither the refusal
// nor its `try:` line may name the flag, in either output mode.
func TestThreadsResolveIsNeverOfferedProvider(t *testing.T) {
	outsideACheckout(t)
	for _, url := range []string{
		"https://github.com/acme/app/issues/7",
		"https://git.example.invalid/acme/app/pull/7",
	} {
		for _, mode := range []string{"--no-json", "--json"} {
			args := []string{"threads", "resolve", url, mode}
			code, out, diag := runCapture(t, args)
			text := out + diag
			if code == 0 || !strings.Contains(text, "try: paste the plain pull request URL") ||
				!strings.Contains(text, "<owner/repo> <pr>") || strings.Contains(text, "--provider") {
				t.Errorf("%q: exit %d, want a pair remedy without --provider\n%s", args, code, text)
			}
		}
	}
}

// checkTargetHint pins the flags one invocation's `try:` line names, the
// positionals it offers, and that loop is never offered a <pr>.
func checkTargetHint(t *testing.T, args []string, takes string, names []string) {
	t.Helper()
	_, _, diag := runCapture(t, args)
	_, hint, _ := strings.Cut(diag, "\ntry: ")
	hint, _, _ = strings.Cut(hint, "\n")
	if got := testkit.HintNames(diag); !slices.Equal(got, names) || !strings.Contains(hint, takes) {
		t.Errorf("%q: try: line names %q, want %q and %s\n%s", args, got, names, takes, diag)
	}
	if args[0] == "loop" && strings.Contains(hint, "<pr") {
		t.Errorf("%q: loop takes no <pr>, the line offers one\n%s", args, diag)
	}
}
