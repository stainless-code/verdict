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

func bindingGap(patch *jq.Obj, receipt *core.VerifyReceipt, entries []any) string {
	if cmd, _ := patch.Get("verifyCmd"); jq.StrOf(cmd) != receipt.Command {
		return "the verify receipt ran another command"
	}
	if receipt.Sig == "" {
		return ""
	}
	return verifycore.ReceiptSigGap(receipt.Sig, NamedFinding(patch, entries), entries)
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
		return core.VerifyUnproven, ""
	case err != nil || gap != "":
		return core.VerifyUnproven, gap
	case graded != receipt.Tree:
		return core.VerifyStale, fmt.Sprintf("it ran on content tree %s, and the bundle grades %s",
			readcommon.ShortSHA(receipt.Tree), readcommon.ShortSHA(graded))
	}
	return core.VerifyFreshPass, ""
}

// NamedFinding returns the full sig of the finding patch.json names, or ""
// when it names none.
func NamedFinding(patch *jq.Obj, entries []any) string {
	for _, key := range []string{"findingSig", "sig"} {
		v, _ := patch.Get(key)
		if sig, ok := v.(string); ok && sig != "" {
			return readcommon.ResolveSig(entries, sig)
		}
	}
	return ""
}
