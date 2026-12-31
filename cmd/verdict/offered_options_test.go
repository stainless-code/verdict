package main

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

var optionPattern = regexp.MustCompile(`--[a-z][a-z-]*`)

// What a refusal over a cost advises has to be possible in the command that
// was refused. The evals look at the messages in the same way.
func TestACostRefusalAdvisesOnlyOptionsOfItsCommand(t *testing.T) {
	t.Parallel()
	for _, verb := range []string{"fetch", "fetch-local", "run", "loop", "drain", "demo", "backtest"} {
		for _, code := range []string{"spend-capped", "budget-unknown", "budget-exceeded", "budget-unpriceable", "spend-unreadable"} {
			requireOwnOptions(t, verb, core.VerbRefusalHint(verb, &core.RefusalError{Code: code}))
		}
	}
}

func requireOwnOptions(t *testing.T, verb, hint string) {
	t.Helper()
	for _, option := range optionPattern.FindAllString(hint, -1) {
		if !strings.Contains(verbUsage(verb), option) {
			t.Errorf("%s has no %s, but a hint offers it: %s", verb, option, hint)
		}
	}
}
