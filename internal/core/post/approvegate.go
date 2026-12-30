package postcore

import (
	"fmt"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/coverage"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/core/reviewdoc"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/untrusted"
)

// unmetPoints are the points of the issue this review calls not met.
func (st *state) unmetPoints() []string {
	var points []string
	for _, failure := range reviewdoc.SpecFailures(st.review) {
		points = append(points, failure.Item)
	}
	return points
}

func (st *state) specGate() *core.RefusalError {
	points := st.unmetPoints()
	if len(points) == 0 || st.flags.Force {
		return nil
	}
	return &core.RefusalError{Code: codeApproveBlocked, Message: core.Msgf(msgApproveUnmet, strings.Join(points, "; "))}
}

// coverageGate asks of an approval what `gate` asks by default.
func (st *state) coverageGate() *core.RefusalError {
	missing := recordcore.MissingCoverage(st.merged.Coverage)
	if missing == "" || st.flags.Force {
		return nil
	}
	return &core.RefusalError{
		Code: coverage.CodeIncomplete, Message: core.Msgf(msgApproveUncovered, missing),
		ChunksMissing: st.merged.Coverage != nil && st.merged.Coverage.Chunked,
	}
}

// markForcedApproval writes into the posted text and into post.json that the
// approval was forced, and past what.
func (st *state) markForcedApproval() {
	if st.event != eventApprove {
		return
	}
	if st.unknownThreads > 0 {
		st.markForced(&core.ForcedPost{Reason: codeApproveBlocked, Detail: fmt.Sprintf(detailThreads, st.unknownThreads)}, msgForcedThreads)
	}
	if missing := recordcore.MissingCoverage(st.merged.Coverage); missing != "" {
		st.markForced(&core.ForcedPost{Reason: coverage.CodeIncomplete, Detail: missing}, msgForcedUncovered)
	}
	if open := strings.Join(st.unmetPoints(), "; "); open != "" {
		st.markForced(&core.ForcedPost{Reason: codeApproveBlocked, Detail: open}, msgForcedUnmet)
	}
	if open := st.standingFindings(); open != nil {
		st.markForced(open, msgForcedFindings)
	}
}

func (st *state) markForced(past *core.ForcedPost, banner string) {
	st.forced = append(st.forced, *past)
	st.warn("forced past " + past.Reason + ": " + past.Detail)
	st.banners = append([]string{banner + untrusted.InlineProse(past.Detail)}, st.banners...)
}

const namedFindings = 3

func stands(entry any) bool {
	status := readcommon.StatusOf(entry)
	return status == statusOpen || status == "deferred"
}

// standingFindings are the open and deferred findings an approval goes past.
// One that this post withholds is counted and never named.
func (st *state) standingFindings() *core.ForcedPost {
	past := core.ForcedPost{Reason: codeApproveBlocked}
	var named []string
	for _, entry := range st.merged.Entries {
		if !stands(entry) {
			continue
		}
		sig := jq.StrOf(readcommon.FieldOf(entry, "sig"))
		past.Sigs = append(past.Sigs, sig)
		if len(named) < namedFindings && readcommon.WithheldSource(entry) == "" {
			named = append(named, readcommon.Locator(entry)+" ("+readcommon.Prefix(sig)+")")
		}
	}
	if len(past.Sigs) == 0 {
		return nil
	}
	past.Detail = namedAndMore(named, len(past.Sigs)-len(named))
	return &past
}

func namedAndMore(named []string, more int) string {
	switch {
	case len(named) == 0:
		return fmt.Sprintf("%d withheld", more)
	case more > 0:
		return strings.Join(named, ", ") + fmt.Sprintf(" and %d more", more)
	}
	return strings.Join(named, ", ")
}
