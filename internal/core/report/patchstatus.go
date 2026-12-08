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
// carries is dropped. It refuses only when ctx ended.
func markPatchStatus(ctx context.Context, st *state) *core.RefusalError {
	patch, ok := st.patch.(*jq.Obj)
	if !ok {
		return nil
	}
	patch.Delete(patchStatusKey)
	status, why := patchOutcome(ctx, st, patch)
	if ctx.Err() != nil {
		return &core.RefusalError{Code: codeCanceled, Message: msgCanceled}
	}
	if status == "" {
		return nil
	}
	patch.Set(patchStatusKey, status)
	if why != "" && status != core.VerifyFreshPass {
		st.warn(fmt.Sprintf("patch.json's verify outcome is %s (%s) — not a pass; run verdict verify on the graded content",
			status, why))
	}
	return nil
}

// patchOutcome judges the patch against the receipt; status is "" when
// neither claims a run.
func patchOutcome(ctx context.Context, st *state, patch *jq.Obj) (status, why string) {
	_, claimed := patch.Get("verifyExit")
	receipt, found, problem := verifycore.ReadVerifyReceipt(st.dir)
	switch {
	case !claimed && !found:
		return "", ""
	case !found || problem != "":
		return core.VerifyUnproven, "no readable verify receipt backs it"
	}
	if gap := bindingGap(patch, &receipt, st.entries); gap != "" {
		return core.VerifyUnproven, gap
	}
	return patchStatus(ctx, st, &receipt)
}

// bindingGap names why the receipt is not of this patch: another command, or
// another finding by the rule record applies.
func bindingGap(patch *jq.Obj, receipt *core.VerifyReceipt, entries []any) string {
	if cmd, _ := patch.Get("verifyCmd"); jq.StrOf(cmd) != receipt.Command {
		return "the verify receipt ran another command"
	}
	if receipt.Sig == "" {
		return ""
	}
	return verifycore.ReceiptSigGap(receipt.Sig, namedFinding(patch, entries), entries)
}

func patchStatus(ctx context.Context, st *state, receipt *core.VerifyReceipt) (status, why string) {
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

// namedFinding is the full sig of the finding patch.json names (findingSig,
// else sig, as verify reads it), "" when it names none.
func namedFinding(patch *jq.Obj, entries []any) string {
	for _, key := range []string{"findingSig", "sig"} {
		v, _ := patch.Get(key)
		if sig, ok := v.(string); ok && sig != "" {
			return readcommon.ResolveSig(entries, sig)
		}
	}
	return ""
}
