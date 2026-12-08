package reportcore

import (
	"context"
	"fmt"

	"github.com/stainless-code/verdict/internal/core"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const patchStatusKey = "verifyStatus"

// markPatchStatus says what patch.json's recorded verify outcome is worth for
// the content the bundle grades, so a verifyExit of 0 from content that has
// moved never reads as a pass. The key is verdict's own: one the file already
// carries is dropped.
func markPatchStatus(ctx context.Context, st *state) {
	patch, ok := st.patch.(*jq.Obj)
	if !ok {
		return
	}
	patch.Delete(patchStatusKey)
	_, claimed := patch.Get("verifyExit")
	receipt, found, problem := verifycore.ReadVerifyReceipt(st.dir)
	if !claimed && !found {
		return
	}
	status, why := core.VerifyUnproven, "no readable verify receipt backs it"
	if found && problem == "" {
		status, why = patchStatus(ctx, st, patch, &receipt)
	}
	patch.Set(patchStatusKey, status)
	if why != "" && status != core.VerifyFreshPass {
		st.warn(fmt.Sprintf("patch.json's verify outcome is %s (%s) — not a pass; run verdict verify on the graded content",
			status, why))
	}
}

func patchStatus(ctx context.Context, st *state, patch *jq.Obj, receipt *core.VerifyReceipt) (status, why string) {
	if cmd, _ := patch.Get("verifyCmd"); jq.StrOf(cmd) != receipt.Command {
		return core.VerifyUnproven, "the verify receipt ran another command"
	}
	if receipt.Exit != 0 || receipt.TimedOut {
		return core.VerifyFail, ""
	}
	var commander core.Commander
	if st.req.Runtime != nil {
		commander = st.req.Commander
	}
	graded, gap, err := verifycore.BundleGradedTree(ctx, commander, st.req.RepoRootPath(), st.dir)
	switch {
	case commander == nil && gap != "":
		// A surface that runs no git cannot read a PR head's tree: the status
		// says the pass is unproven there, with nothing for the operator to do.
		return core.VerifyUnproven, ""
	case err != nil || gap != "":
		return core.VerifyUnproven, gap
	case graded != receipt.Tree:
		return core.VerifyStale, fmt.Sprintf("it ran on content tree %s, and the bundle grades %s",
			readcommon.ShortSHA(receipt.Tree), readcommon.ShortSHA(graded))
	}
	return core.VerifyFreshPass, ""
}
