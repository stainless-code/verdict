package reportcore

import (
	"fmt"
	"slices"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/approval"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func loadRunPolicy(st *state) *core.RefusalError {
	rs, ref := config.VerifyRunState(st.dir)
	if ref != nil {
		return ref
	}
	if rs == nil {
		st.warn("run bundle has no typed evidence (pre-typed bundle?) — rendering without policy floors")
		return nil
	}
	st.policy = rs
	return nil
}

func evaluateCompliance(st *state) {
	if st.policy == nil || st.policy.Resolved == nil {
		return
	}
	decided := config.EvaluateReadCompliance(st.policy, st.headSHA, readFindingViews(st.entries))
	if !decided.HasPolicy {
		return
	}
	st.decisionCompliance = &decided
	comp := config.EvaluateReadCompliance(st.policy, st.headSHA,
		readFindingViews(approval.EligibleFindings(st.entries)))
	st.compliance = &comp
	st.requiredGaps = requiredProfileGaps(st, &comp)
	warnCompliance(st, &comp)
}

func warnCompliance(st *state, comp *config.ReadCompliance) {
	if n := len(comp.Blockers); n > 0 {
		st.warn(fmt.Sprintf("compliance: %d open finding(s) violate a captured requirement — approval is blocked", n))
	}
	if !comp.Unverified && len(comp.Pending) > 0 {
		st.warn(fmt.Sprintf("compliance: %d required check(s) pending for saved head %s",
			len(comp.Pending), readcommon.ShortSHA(st.headSHA)))
	}
	if comp.Unverified {
		st.warn("compliance: captured provenance unavailable — required checks stay unknown, never passing")
	}
	for _, gap := range st.requiredGaps {
		st.warn("compliance: " + gap)
	}
}

const (
	gapPrefixWork = "required work: "
	gapPrefixLens = "required lens evidence: "
)

func requiredProfileGaps(st *state, comp *config.ReadCompliance) []string {
	if comp == nil || !comp.HasPolicy || st.policy.Resolved == nil {
		return nil
	}
	var gaps []string
	for _, gap := range verifycore.DeepGaps(st.policy, st.dir, st.headSHA, st.req.RepoRootPath()) {
		gaps = append(gaps, gapPrefixWork+gap)
	}
	usage := config.ReadLensUsage(st.policy, st.dir)
	for _, violation := range usage.Violations() {
		gaps = append(gaps, gapPrefixLens+violation.Detail)
	}
	return gaps
}

func readFindingViews(entries []any) []config.FindingView {
	out := make([]config.FindingView, 0, len(entries))
	for _, entry := range entries {
		out = append(out, config.FindingView{
			Sig:      jqStrOf(entry, "sig"),
			Path:     jqStrOf(entry, "path"),
			Category: jqStrOf(entry, "category"),
			Severity: jqStrOf(entry, "severity"),
			Status:   jqStrOf(entry, "status"),
		})
	}
	return out
}

func jqStrOf(entry any, key string) string {
	return jq.StrOf(readcommon.FieldOf(entry, key))
}

func warnedByCompliance(st *state, prefixed string) bool {
	return slices.Contains(st.requiredGaps, prefixed)
}

func warnLensUsage(st *state) {
	if st.policy == nil || st.policy.Resolved == nil {
		return
	}
	usage := config.ReadLensUsage(st.policy, st.dir)
	for _, violation := range usage.Violations() {
		if warnedByCompliance(st, gapPrefixLens+violation.Detail) {
			continue
		}
		st.warn("profile lens evidence: " + violation.Detail)
	}
}

func warnDeepValidation(st *state) {
	if st.policy == nil || st.policy.Resolved == nil {
		return
	}
	for _, gap := range verifycore.DeepGaps(st.policy, st.dir, st.headSHA, st.req.RepoRootPath()) {
		if warnedByCompliance(st, gapPrefixWork+gap) {
			continue
		}
		st.warn(gap)
	}
}

func applyDisplayFloor(st *state) {
	rs := st.policy
	kept := make([]readcommon.Ranked, 0, len(st.ranked))
	for _, item := range st.ranked {
		if config.BelowDisplayFloor(rs, item.Entry) {
			continue
		}
		kept = append(kept, item)
	}
	st.view = kept
}
