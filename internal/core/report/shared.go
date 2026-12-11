package reportcore

import (
	"slices"
	"strings"

	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	revalidatorActor = "revalidator"
	addressedEvent   = "addressed"
)

func withSharedNote(st *state, detail string) string {
	receipt, found, problem := verifycore.ReadVerifyReceipt(st.dir)
	if !found || problem != "" || len(receipt.Shared) == 0 || !revalidatedBy(st.entries, receipt.Command) {
		return detail
	}
	return detail + "; receipt used shared directories: " + strings.Join(receipt.Shared, ", ")
}

func revalidatedBy(entries []any, command string) bool {
	return slices.ContainsFunc(entries, func(entry any) bool {
		history, ok := readcommon.FieldOf(entry, "history").([]any)
		return ok && slices.ContainsFunc(history, func(ev any) bool { return revalidation(ev, command) })
	})
}

func revalidation(ev any, command string) bool {
	return readcommon.FieldOf(ev, "actor") == revalidatorActor && readcommon.FieldOf(ev, "event") == addressedEvent &&
		jq.StrOf(readcommon.FieldOf(ev, "note")) == command
}
