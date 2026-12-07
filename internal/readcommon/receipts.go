package readcommon

import (
	"strings"

	"github.com/stainless-code/verdict/internal/core"
)

// CodeSpendUnreadable refuses a spend receipt that is there but cannot be
// counted. Consent approves spend over a limit, never a receipt nothing can
// read, so no flag lifts it.
const CodeSpendUnreadable = "spend-unreadable"

// unreadableNamed is how many receipts one refusal names before it counts the
// rest.
const unreadableNamed = 3

// SpendUnreadable is the refusal for the receipts errs name, each carrying its
// own remedy.
func SpendUnreadable(errs ...error) *core.RefusalError {
	named := make([]string, 0, unreadableNamed)
	for _, err := range errs[:min(len(errs), unreadableNamed)] {
		named = append(named, err.Error())
	}
	more := ""
	if rest := len(errs) - len(named); rest > 0 {
		more = core.Msgf(" (and %d more)", rest)
	}
	return &core.RefusalError{Code: CodeSpendUnreadable, Message: core.Msgf(
		"cannot count recorded spend, and an unreadable receipt is never $0: %s%s",
		strings.Join(named, "; "), more)}
}
