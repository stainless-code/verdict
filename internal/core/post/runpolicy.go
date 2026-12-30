package postcore

import (
	"fmt"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/approval"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const (
	// CodeRequirementBlocked refuses a binding approval whose stored findings
	// violate an applicable block clause.
	CodeRequirementBlocked = "requirement-blocked"
	// CodeBindRequired refuses a binding approval the effective
	// require_bind demands without --bind.
	CodeBindRequired = "bind-required"
	// CodeRequirementUnmet refuses a binding approval whose selected
	// typed check has no passing evidence for the reviewed head.
	CodeRequirementUnmet = "requirement-unmet"
)

type runPolicy struct {
	state *config.RunState
}

func (st *state) loadRunPolicy() *core.RefusalError {
	rs, ref := config.VerifyRunState(st.dir)
	if ref != nil {
		return ref
	}
	if rs == nil {
		st.warn("run bundle has no typed evidence (pre-typed bundle?) — proceeding without repository requirements")
		return nil
	}
	st.policy = &runPolicy{state: rs}
	return nil
}

func (st *state) complianceGate() *core.RefusalError {
	if st.policy == nil || st.policy.state.Resolved == nil {
		return nil
	}
	rs := st.policy.state
	blocked := config.CheckCompliance(rs.Resolved, rs.Root.Clauses, policyFindings(st.merged.Entries))
	st.recordCompliance(rs, blocked)
	if len(blocked) == 0 || st.flags.Approve != approveTrue || !st.flags.Bind || st.flags.RequestChanges {
		return nil
	}
	first := blocked[0]
	return &core.RefusalError{Code: CodeRequirementBlocked, Message: core.Msgf(
		msgRequirementBlocked, findingLabel(&first.Finding), first.Clause,
		strings.Join(first.Sources, ", "), blockingGroup(&first))}
}

func blockingGroup(blocker *config.BlockingFinding) string {
	if blocker.GroupKnown {
		return groupDesc(blocker.GroupLabel, blocker.Group)
	}
	return "no plan group (root clauses)"
}

func policyFindings(entries []any) []config.FindingView {
	var out []config.FindingView
	for _, entry := range entries {
		m, ok := entry.(*jq.Obj)
		if !ok || m == nil || !approval.Verified(m) {
			continue
		}
		path, _ := m.Get("path")
		category, _ := m.Get("category")
		severity, _ := m.Get("severity")
		status, _ := m.Get("status")
		sig, _ := m.Get("sig")
		out = append(out, config.FindingView{
			Sig:      jq.StrOf(sig),
			Path:     jq.StrOf(path),
			Category: jq.StrOf(category),
			Severity: jq.StrOf(severity),
			Status:   jq.StrOf(status),
		})
	}
	return out
}

func findingLabel(finding *config.FindingView) string {
	label := "[" + finding.Category + "/" + finding.Severity + "]"
	if finding.Path != "" {
		label = finding.Path + " " + label
	}
	return untrusted.Line(label)
}

type checkEvidence struct {
	check  string
	detail string
	passed bool
}

func groupDesc(label, id string) string {
	return fmt.Sprintf("group %q (id %s)", label, id)
}

func (st *state) recordCompliance(rs *config.RunState, blocked []config.BlockingFinding) {
	failed, rootFailure := blockedGroups(blocked)
	conflicted, conflictRoot := conflictGroups(config.PrivacyConflicts(rs))
	for _, scope := range config.CheckScopes(rs.Resolved.Plan, &rs.Root) {
		if !slices.Contains(scope.Checks, config.CheckNoOpenAboveBlock) {
			continue
		}
		st.recordCheck(rs, scope, complianceFact(scope.ID, failed, rootFailure, conflicted, conflictRoot))
	}
}

func complianceFact(id string, failed map[string]bool, rootFailure bool,
	conflicted map[string]bool, conflictRoot bool,
) checkEvidence {
	fact := checkEvidence{
		check:  config.CheckNoOpenAboveBlock,
		passed: !failed[id] && !rootFailure && !conflicted[id] && !conflictRoot,
	}
	if fact.passed {
		return fact
	}
	fact.detail = "block clause violation in stored findings"
	if conflicted[id] || conflictRoot {
		fact.detail = "required review withholds an excluded path (privacy conflict)"
	}
	return fact
}

func conflictGroups(conflicts []config.PrivacyConflict) (map[string]bool, bool) {
	failed := map[string]bool{}
	root := false
	for i := range conflicts {
		if conflicts[i].Group == "" {
			root = true
			continue
		}
		failed[conflicts[i].Group] = true
	}
	return failed, root
}

func (st *state) evidenceGate() *core.RefusalError {
	if st.merged.Approval == nil || !st.merged.Approval.Insufficient {
		return nil
	}
	reason := strings.TrimPrefix(st.merged.Approval.Reason, core.CodeReviewInsufficient+": ")
	if len(st.unmetPoints()) > 0 {
		return &core.RefusalError{Code: core.CodeReviewInsufficient, Message: core.Msgf(msgApproveUnmetInsufficient, reason)}
	}
	return &core.RefusalError{Code: core.CodeReviewInsufficient, Message: core.Msgf("%s", reason)}
}

func (st *state) privacyConflictGate() *core.RefusalError {
	if st.policy == nil || st.policy.state.Resolved == nil {
		return nil
	}
	conflicts := config.PrivacyConflicts(st.policy.state)
	if len(conflicts) == 0 {
		return nil
	}
	first := conflicts[0]
	where := "the whole review"
	if first.Group != "" {
		where = groupDesc(first.GroupLabel, first.Group)
	}
	return &core.RefusalError{Code: CodeRequirementUnmet, Message: core.Msgf(
		"required review for %s in %s withholds that path by exclusion rule %q — compliance is unmet and conflicted; "+
			"adjust the review scope or requirements, then re-fetch (comments and non-approving runs can record the conflict), "+
			"and never disclose the withheld bytes", first.Path, where, first.Rule)}
}

func blockedGroups(blocked []config.BlockingFinding) (map[string]bool, bool) {
	failed := map[string]bool{}
	rootFailure := false
	for i := range blocked {
		if !blocked[i].GroupKnown {
			rootFailure = true
			continue
		}
		failed[blocked[i].Group] = true
	}
	return failed, rootFailure
}

func (st *state) recordCheck(rs *config.RunState, scope config.CheckScope, fact checkEvidence) {
	if scope.ID == "" {
		return
	}
	obs := config.CheckObservation{
		Check: fact.check, Group: scope.ID, Head: st.commitID,
		At: st.now, Detail: fact.detail, Passed: fact.passed,
	}
	if st.flags.DryRun {
		rs.Outcomes = append(rs.Outcomes, obs)
		return
	}
	if !config.OutcomeChanged(rs, &obs) {
		return
	}
	if ok, serr := config.AppendOutcome(st.dir, &obs); !ok {
		st.warnOutcome(serr)
		return
	}
	rs.Outcomes = append(rs.Outcomes, obs)
}

func (st *state) recordChecks(rs *config.RunState, fact checkEvidence) {
	for _, scope := range config.CheckScopes(rs.Resolved.Plan, &rs.Root) {
		if slices.Contains(scope.Checks, fact.check) {
			st.recordCheck(rs, scope, fact)
		}
	}
}

func (st *state) requiresCheck(check string) bool {
	if st.policy == nil || st.policy.state.Resolved == nil {
		return false
	}
	rs := st.policy.state
	for _, scope := range config.CheckScopes(rs.Resolved.Plan, &rs.Root) {
		if slices.Contains(scope.Checks, check) {
			return true
		}
	}
	return false
}

func unmetScopes(rs *config.RunState, check, head string) []config.ScopeStatus {
	scopes := config.CheckScopes(rs.Resolved.Plan, &rs.Root)
	var out []config.ScopeStatus
	for i, status := range config.ObserveScopes(scopes, rs.Outcomes, head) {
		if slices.Contains(scopes[i].Checks, check) && !status.Checks[check] {
			out = append(out, status)
		}
	}
	return out
}

func latestDetail(rs *config.RunState, group, check, head string) string {
	for _, obs := range slices.Backward(rs.Outcomes) {
		if obs.Check == check && obs.Group == group && obs.Head == head {
			return obs.Detail
		}
	}
	return "no evidence recorded"
}

func (st *state) unmetRefusal(check, hint string) *core.RefusalError {
	rs := st.policy.state
	unmet := unmetScopes(rs, check, st.commitID)
	if len(unmet) == 0 {
		return nil
	}
	first := unmet[0]
	return &core.RefusalError{Code: CodeRequirementUnmet, Message: core.Msgf(
		msgRequirementUnmet, check, groupDesc(first.Label, first.ID),
		readcommon.ShortSHA(st.commitID),
		latestDetail(rs, first.ID, check, st.commitID), hint)}
}

func (st *state) headCurrent() bool {
	return st.fetchedSHA != "" && st.liveSHA != "" && st.liveSHA == st.fetchedSHA
}

func (st *state) headDetail() string {
	switch {
	case st.fetchedSHA == "":
		return "the bundle carries no fetched head"
	case st.liveSHA == "":
		return "live head lookup failed"
	case st.liveSHA == st.fetchedSHA:
		return "live head " + readcommon.ShortSHA(st.liveSHA) + " matches the fetched head"
	default:
		return "live head " + readcommon.ShortSHA(st.liveSHA) + " moved past the fetched head " + readcommon.ShortSHA(st.fetchedSHA)
	}
}

func (st *state) recordHeadFact() {
	if st.policy == nil || st.policy.state.Resolved == nil {
		return
	}
	st.recordChecks(st.policy.state, checkEvidence{
		check: config.CheckHeadCurrent, passed: st.headCurrent(), detail: st.headDetail(),
	})
}

func (st *state) headGate() *core.RefusalError {
	if !st.requiresCheck(config.CheckHeadCurrent) {
		return nil
	}
	return st.unmetRefusal(config.CheckHeadCurrent, msgHintHead)
}

func (st *state) warnOutcome(serr error) {
	if serr != nil {
		st.warn(fmt.Sprintf("check outcome not recorded: %v", serr))
		return
	}
	st.warn("run bundle absent — check outcome not recorded")
}

func (st *state) deepValidationGate() *core.RefusalError {
	if st.policy == nil || st.policy.state.Resolved == nil {
		return nil
	}
	rs := st.policy.state
	root, ref := st.certifiedRoot()
	if ref != nil {
		return ref
	}
	return st.deepGroupsGap(rs, root)
}

func (st *state) certifiedRoot() (string, *core.RefusalError) {
	path := ""
	if st.req != nil {
		path = st.req.RepoRootPath()
	}
	root, ref := verifycore.CanonicalRoot(path)
	if ref != nil {
		return "", &core.RefusalError{
			Code:    CodeRequirementUnmet,
			Message: core.Msgf("deep validation cannot certify the reviewed root: %s", ref.Message),
		}
	}
	return root, nil
}

func (st *state) deepGroupsGap(rs *config.RunState, root string) *core.RefusalError {
	for i := range rs.Resolved.Plan.Groups {
		group := &rs.Resolved.Plan.Groups[i]
		if group.Depth != profileDepthDeep {
			continue
		}
		if ref := st.deepGroupGap(rs, root, group); ref != nil {
			return ref
		}
	}
	return nil
}

func (st *state) deepGroupGap(rs *config.RunState, root string, group *config.PlanGroup) *core.RefusalError {
	receipt, found, ref := verifycore.ReadValidationReceipt(st.dir, group.ID)
	name := groupDesc(group.Label, group.ID)
	var why string
	switch {
	case ref != nil:
		why = ref.Message
	case !found:
		why = "no validation receipt exists — run verify --group " + group.ID + " --command <cmd> first"
	case !verifycore.ReceiptCurrent(&receipt, rs.Name, rs.InputsSHA256, group.ID, st.fetchedSHA) || receipt.RepoRoot != root:
		why = "its validation receipt is stale (run, group, head, or root moved) — " +
			"re-run verify --group " + group.ID + " at the reviewed head"
	default:
		return nil
	}
	return &core.RefusalError{Code: CodeRequirementUnmet, Message: core.Msgf(msgDeepValidation, name, why)}
}

func (st *state) lensApprovalGate() *core.RefusalError {
	if st.policy == nil || st.policy.state.Resolved == nil {
		return nil
	}
	usage := config.ReadLensUsage(st.policy.state, st.dir)
	violations := usage.Violations()
	if len(violations) == 0 {
		return nil
	}
	first := violations[0]
	return &core.RefusalError{Code: CodeRequirementUnmet, Message: core.Msgf(
		msgLensGate, first.Detail, msgLensFix)}
}

func (st *state) bindRequiredGate() *core.RefusalError {
	if st.policy == nil {
		return nil
	}
	if !st.policy.state.Root.RequireBind {
		return nil
	}
	wantBind := st.flags.Approve == approveTrue || st.flags.RequestChanges
	if wantBind && !st.flags.Bind {
		return &core.RefusalError{Code: CodeBindRequired, Message: msgRequireBind}
	}
	return nil
}

func (st *state) floorPayload() ([]any, string, []core.FloorScope) {
	floor := st.globalPostFloor()
	kept := make([]any, 0, len(st.merged.Entries))
	withheld := make([]core.FloorScope, 0, len(st.merged.Entries))
	for _, entry := range st.merged.Entries {
		source := readcommon.WithheldSource(entry)
		if st.belowFloor(entry) || source == "below-severity" {
			withheld = append(withheld, st.floorScope(entry, floor))
			continue
		}
		if source == "" {
			kept = append(kept, entry)
		}
	}

	return kept, floor, withheld
}

func scopedFloors(withheld []core.FloorScope) []core.FloorScope {
	seen := make(map[core.FloorScope]bool, len(withheld))
	out := make([]core.FloorScope, 0, len(withheld))
	for _, sc := range withheld {
		if sc.Path == "" || seen[sc] {
			continue
		}
		seen[sc] = true
		out = append(out, sc)
	}
	slices.SortFunc(out, func(a, b core.FloorScope) int {
		return strings.Compare(a.Path, b.Path)
	})
	return out
}

func scopedFloorOf(rs *config.RunState, entry any, baseline string) core.FloorScope {
	m, ok := entry.(*jq.Obj)
	if !ok || m == nil {
		return core.FloorScope{}
	}
	path, _ := m.Get("path")
	name := jq.StrOf(path)
	if name == "" {
		return core.FloorScope{}
	}
	floor := config.PostFloorFor(rs, name)
	if floor == "" || floor == baseline {
		return core.FloorScope{}
	}
	return core.FloorScope{Path: name, Floor: floor}
}

func postRunState(st *state) *config.RunState {
	if st.policy == nil {
		return nil
	}
	return st.policy.state
}

func (st *state) observeLiveThreads(count int, readable bool, reason string) {
	fact := checkEvidence{check: config.CheckNoLiveThreads, passed: readable && count == 0}
	switch {
	case !readable:
		fact.detail = "live thread read failed: " + reason
	case count == 0:
		fact.detail = "no unresolved live threads"
	default:
		fact.detail = fmt.Sprintf("%d unresolved live thread(s)", count)
	}
	st.recordChecks(st.policy.state, fact)
}
