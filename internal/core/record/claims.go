package recordcore

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/core"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/kb"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func (st *state) applyVerification() error {
	raw, err := readAgentFile(st.dir + "/verification.json")
	if err != nil {
		if ref := agentRefusal(err); ref != nil {
			return ref
		}
		return nil
	}
	for _, item := range decodeVerifyClaims(raw) {
		st.applyVerificationClaim(item)
		if st.treeErr != nil {
			return &core.RefusalError{Code: codeCanceled, Message: "canceled before the merge completed"}
		}
	}
	return nil
}

func decodeVerifyClaims(raw []byte) []*jq.Obj {
	doc, err := jq.DecodeOrdered(raw)
	if err != nil {
		return nil
	}
	items, ok := doc.([]any)
	if !ok {
		return nil
	}
	var out []*jq.Obj
	for _, item := range items {
		if v, ok := item.(*jq.Obj); ok {
			out = append(out, v)
		}
	}
	return out
}

func (st *state) applyVerificationClaim(v *jq.Obj) {
	vsigRaw, _ := v.Get("sig")
	vsig := jq.R(jq.Alt(vsigRaw, ""))
	if vsig == "" {
		return
	}
	verdictRaw, _ := v.Get("verdict")
	vcmdRaw, _ := v.Get("verifyCmd")
	claim := verifyClaim{
		verdict: jq.R(jq.Alt(verdictRaw, "")),
		vcmd:    jq.R(jq.Alt(vcmdRaw, "")),
	}
	full, code := resolveSig(st.entries, vsig)
	switch code {
	case sigNone:
		st.warn(fmt.Sprintf("verification claim %s ignored (not in store)", readcommon.Prefix(vsig)))
		return
	case sigMany:
		st.warn(fmt.Sprintf("verification claim %s ignored (ambiguous prefix)", readcommon.Prefix(vsig)))
		return
	}
	st.applyVerdict(findEntry(st.entries, full), full, claim)
}

type verifyClaim struct {
	verdict string
	vcmd    string
}

func (st *state) applyVerdict(target *jq.Obj, full string, claim verifyClaim) {
	switch {
	case claim.verdict == "VERIFIED" && claim.vcmd != "":
		tree, treeGap := st.gradedTree()
		if gap := verifyReceiptGap(st.dir, tree, treeGap, full, claim.vcmd, st.entries); gap != "" {
			st.warn(fmt.Sprintf(msgClaimUnbacked, readcommon.Prefix(full), gap))
			if strings.HasPrefix(gap, staleGap) {
				claim.verdict += " (" + core.VerifyStale + ")"
			}
			st.recordRevalidation(target, claim)
			return
		}
		st.applyVerified(target, full, claim.vcmd)
	case claim.verdict == "NOT VERIFIED":
		st.applyNotVerified(target, claim.vcmd)
	default:
		st.recordRevalidation(target, claim)
	}
}

func (st *state) applyVerified(target *jq.Obj, full, vcmd string) {
	if stt, _ := target.Get(fieldStatus); stt != outcomeAddressed {
		target.Set(fieldStatus, outcomeAddressed)
		event := jq.NewObj(
			fieldAt, st.now, fieldEvent, outcomeAddressed, fieldActor, revalidatorForced,
			fieldNote, vcmd, fieldSHA, st.headShort,
		)
		st.stampCode(event, target)
		target.Set(fieldHistory, appendHistory(target, event))
	}
	if !st.dryRun {
		st.kb.ApplyCredit(st.entries, full, outcomeAddressed, revalidatorForced, st.cmd, st.now, st.controls.Has(kb.File))
		stampCredit(st, target)
	}
}

func (st *state) applyNotVerified(target *jq.Obj, vcmd string) {
	event := "revalidation"
	if stt, _ := target.Get(fieldStatus); stt == outcomeAddressed {
		target.Set(fieldStatus, statusOpen)
		event = "reopened"
	}
	target.Set(fieldHistory, appendHistory(target, jq.NewObj(
		fieldAt, st.now, fieldEvent, event, fieldActor, revalidatorForced,
		fieldNote, vcmd, fieldSHA, st.headShort,
	)))
}

func (st *state) recordRevalidation(target *jq.Obj, claim verifyClaim) {
	note := claim.verdict
	if claim.vcmd != "" {
		note = claim.verdict + ": " + claim.vcmd
	}
	target.Set(fieldHistory, appendHistory(target, jq.NewObj(
		fieldAt, st.now, fieldEvent, "revalidation", fieldActor, revalidatorForced,
		fieldNote, note, fieldSHA, st.headShort,
	)))
}

func (st *state) applyTriage() error {
	for _, v := range triageItems(st.review) {
		if err := st.applyTriageClaim(v); err != nil {
			return err
		}
	}
	return nil
}

func triageItems(review *jq.Obj) []*jq.Obj {
	tv, ok := review.Get(fieldTriage)
	if !ok {
		return nil
	}
	arr, isArr := tv.([]any)
	if !isArr {
		return nil
	}
	var out []*jq.Obj
	for _, item := range arr {
		if v, ok := item.(*jq.Obj); ok {
			out = append(out, v)
		}
	}
	return out
}

type triageClaim struct {
	sig    string
	status string
	reason string
}

func (st *state) applyTriageClaim(v *jq.Obj) error {
	tsigRaw, _ := v.Get("sig")
	tstRaw, _ := v.Get(fieldStatus)
	tratRaw, _ := v.Get("rationale")
	claim := triageClaim{
		sig:    jq.R(jq.Alt(tsigRaw, "")),
		status: jq.R(jq.Alt(tstRaw, "")),
		reason: jq.R(jq.Alt(tratRaw, "")),
	}
	if claim.sig == "" {
		return nil
	}
	if claim.status == outcomeAddressed {
		return &core.RefusalError{Code: codeBadTriageStatus, Message: core.Msgf(
			msgTriageAddressed, readcommon.Prefix(claim.sig))}
	}
	if !isTriageStatus(claim.status) {
		return &core.RefusalError{Code: codeBadTriageStatus, Message: core.Msgf(msgBadTriage, claim.status)}
	}
	full, code := resolveSig(st.entries, claim.sig)
	switch code {
	case sigNone:
		st.warn(fmt.Sprintf("triage claim %s ignored (not in store)", readcommon.Prefix(claim.sig)))
		return nil
	case sigMany:
		st.warn("triage claim " + readcommon.Prefix(claim.sig) + " ignored (ambiguous prefix)")
		return nil
	}
	if utf8.RuneCountInString(claim.reason) < minRationaleRunes {
		st.warn("triage claim without rationale, kept prior status: " + readcommon.Prefix(claim.sig))
		return nil
	}
	target := findEntry(st.entries, full)
	if readcommon.StatusOf(target) == claim.status || proposedBefore(target, claim) {
		return nil
	}
	target.Set(fieldHistory, appendHistory(target, jq.NewObj(
		fieldAt, st.now, fieldEvent, readcommon.EventProposed, fieldActor, actorAgent,
		fieldNote, claim.status+": "+claim.reason, fieldSHA, st.headShort,
	)))
	st.propose(target, claim.status, claim.reason)
	return nil
}

// proposedBefore reports a claim that an earlier record noted already.
func proposedBefore(target *jq.Obj, claim triageClaim) bool {
	proposal := readcommon.FieldOf(target, fieldProposal)
	return readcommon.FieldOf(proposal, fieldStatus) == claim.status && readcommon.FieldOf(proposal, problemRationale) == claim.reason
}

func isTriageStatus(s string) bool {
	switch s {
	case statusOpen, exampleWontFix, exampleFalsePositive, "deferred":
		return true
	default:
		return false
	}
}

func stampCredit(st *state, target *jq.Obj) {
	if len(st.kb.Credited) == 0 {
		return
	}
	histRaw, _ := target.Get(fieldHistory)
	hist, ok := histRaw.([]any)
	if !ok || len(hist) == 0 {
		return
	}
	last, ok := hist[len(hist)-1].(*jq.Obj)
	if !ok {
		return
	}
	credited := make([]any, 0, len(st.kb.Credited))
	for _, cr := range st.kb.Credited {
		if m, ok := cr.(map[string]any); ok {
			r := jq.StrOf(m["rule"])
			to := jq.StrOf(m["to"])
			credited = append(credited, jq.NewObj("rule", r, "to", to))
		} else {
			credited = append(credited, cr)
		}
	}
	last.Set("kb_credit", credited)
}

// openedGap refuses a receipt from before the finding was opened by a person or
// by a report with a higher severity.
func openedGap(target *jq.Obj, receipt *core.VerifyReceipt) string {
	if since := readcommon.OpenedSince(target); since > receipt.At {
		return "the verify receipt is from " + receipt.At + ", and the finding was opened again after it, " + since
	}
	return ""
}

func verifyReceiptGap(dir, tree, treeGap, full, vcmd string, entries []any) string {
	receipt, found, problem := verifycore.ReadVerifyReceipt(dir)
	switch {
	case problem != "":
		return "the verify receipt is unreadable: " + problem
	case !found:
		return "no verify receipt: " + verifycore.ReceiptFile + " is missing"
	case receipt.Exit != 0:
		return fmt.Sprintf("the verify receipt failed with exit=%d", receipt.Exit)
	case receipt.TimedOut:
		return "the verify receipt timed out"
	}
	if gap := openedGap(findEntry(entries, full), &receipt); gap != "" {
		return gap
	}
	return receiptBindingGap(&receipt, tree, treeGap, full, vcmd, entries)
}

func receiptBindingGap(receipt *core.VerifyReceipt, tree, treeGap, full, vcmd string, entries []any) string {
	if receipt.Command != vcmd {
		return fmt.Sprintf("the verify receipt ran %q, not the claim's %q", receipt.Command, vcmd)
	}
	if receipt.Sig != "" {
		if gap := verifycore.ReceiptSigGap(receipt.Sig, full, entries); gap != "" {
			return gap
		}
	}
	if receipt.Tree == "" {
		return "the verify receipt names no content tree"
	}
	if treeGap != "" {
		return treeGap
	}
	if receipt.Tree != tree {
		return fmt.Sprintf(staleGap+"the verify receipt covers content tree %s, not the graded content's %s",
			readcommon.ShortSHA(receipt.Tree), readcommon.ShortSHA(tree))
	}
	return ""
}

func (st *state) gradedTree() (tree, gap string) {
	if !st.treeRead {
		st.treeRead = true
		st.tree, st.treeGap, st.treeErr = st.readTree()
	}
	return st.tree, st.treeGap
}

const staleGap = core.VerifyStale + ": "
