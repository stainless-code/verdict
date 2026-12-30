package run

import (
	"context"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const movedState = "the reviewed files changed while the agents ran. The agents read them as they were at the launch, " +
	"and record refuses this review until they are back in that state; re-run fetch-local to review the new one"

// refuseMovedState refuses, before anything is paid for, a launch whose result
// record could not take: uncommitted work that changed since the fetch, or two
// finders on a bundle that names nothing to bind their results to.
func (st *state) refuseMovedState(ctx context.Context, dir string) *core.RefusalError {
	if st.readsNoState() {
		return nil
	}
	ref := readcommon.CheckLocalFresh(ctx, st.commander(), st.workDir(), dir)
	if ctx.Err() != nil {
		return st.refuse(codeCanceled, msgCanceled)
	}
	if ref == nil && st.twoFinders && readcommon.OpenBundle(dir).Reviewed() == "" {
		return st.refuse(codeMissingBundle, "the bundle names neither a head commit nor the uncommitted state it "+
			"holds, so the results of two finders cannot be bound to it")
	}
	return ref
}

func (st *state) warnMovedState(ctx context.Context, dir string) {
	if st.readsNoState() || ctx.Err() != nil {
		return
	}
	if ref := readcommon.CheckLocalFresh(ctx, st.commander(), st.workDir(), dir); ref != nil && ctx.Err() == nil {
		st.warn(movedState)
	}
}

// readsNoState is a launch that reviews nothing: one that only prints its
// command, or one that drafts replies to threads.
func (st *state) readsNoState() bool { return st.req.Print || st.drainDigest != "" }
