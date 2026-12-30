package postcore

import (
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/reviewdoc"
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

// markForcedApproval writes into the posted text and into post.json that the
// approval was forced, and past which points.
func (st *state) markForcedApproval() {
	points := st.unmetPoints()
	if st.event != eventApprove || len(points) == 0 {
		return
	}
	open := strings.Join(points, "; ")
	st.forced = append(st.forced, core.ForcedPost{Reason: codeApproveBlocked, Detail: open})
	st.warn("forced past " + codeApproveBlocked + ": " + open)
	st.banners = append([]string{core.Msgf(msgForcedUnmet, untrusted.InlineProse(open))}, st.banners...)
}
