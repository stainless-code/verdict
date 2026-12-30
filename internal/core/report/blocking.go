package reportcore

import (
	"slices"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// WhatIsWrong is Blocking with Dismiss below it, for a reader without the
// gate's own next step.
func (r *Response) WhatIsWrong() []string {
	if len(r.Blocking) == 0 {
		return nil
	}
	return append(slices.Clone(r.Blocking), r.Dismiss)
}

// behindTheNo lists those findings, and names the command that dismisses one.
func behindTheNo(st *state) (lines []string, dismiss string) {
	findings := findingsBehindTheNo(st)
	if len(findings) == 0 {
		return nil, ""
	}
	return readcommon.BlockingLines(findings, st.req.Repo, st.req.Pr),
		readcommon.DismissLine(findings, st.req.Repo, st.req.Pr)
}

// findingsBehindTheNo are the open findings a failed gate stands on: those in
// the requested tier, confirmed or not, and those a block clause names.
func findingsBehindTheNo(st *state) []any {
	threshold := core.TierRank(st.flags.Check)
	return slices.DeleteFunc(readcommon.VisibleFindings(st.entries), func(e any) bool {
		return (st.flags.Check == "" || !openInTier(e, threshold, st.flags.Category)) && !blockedByClause(st, e)
	})
}

func blockedByClause(st *state, entry any) bool {
	if st.compliance == nil {
		return false
	}
	sig := jq.StrOf(readcommon.FieldOf(entry, keyFixSig))
	for i := range st.compliance.Blockers {
		if st.compliance.Blockers[i].Finding.Sig == sig {
			return true
		}
	}
	return false
}

// humanNext is the next step in the words of the bundle at hand. Only a posted
// review has threads.
func humanNext(st *state, open int) string {
	switch {
	case open == 0:
		return nextStep(open)
	case isLocalDir(st.dir):
		return "fix the open findings or dismiss them, then fetch, review and record again"
	case !isRegular(st.dir + "/post.json"):
		return "fix the open findings or dismiss them, then post the review"
	}
	return nextStep(open)
}
