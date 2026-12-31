package run

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/coverage"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storelock"
)

type begun struct {
	before *readcommon.Unfinished
	at     string
	// state is what the bundle held when the reviewer began.
	state string
}

// judged are the refusals about what a review says. Its reviewer has ended by
// itself, so what it wrote is a review, and `record` judges it once more.
var judged = []string{recordcore.CodeBadReviewInput, codeRepairExhausted, coverage.CodeIncomplete, core.CodeReviewInsufficient}

// holdReview lets one review at a time work on a bundle. The system frees the
// lock when verdict is killed.
func (st *state) holdReview(ctx context.Context, args *launchArgs) (release func(), ref *core.RefusalError) {
	if st.readsNoState() {
		return func() {}, nil
	}
	release, err := readcommon.LockReview(ctx, args.bundleRoot(), reviewWait)
	switch {
	case errors.Is(err, storelock.ErrBusy):
		return nil, st.refuse("store-busy", core.Msgf("another verdict run is reviewing %s: wait until it has ended", args.bundle))
	case err != nil && ctx.Err() != nil:
		return nil, st.refuse(codeCanceled, msgCanceled)
	case err != nil:
		return nil, st.refuse(codeRecordFailed, core.Msgf("cannot lock %s for this review: %v", args.bundle, err))
	}
	if ref := readcommon.FetchUnfinished(st.req.RepoRootPath(), args.bundleRoot()); ref != nil {
		release()
		return nil, ref
	}
	return release, nil
}

// reviewWait covers a run that is just ending. A review takes minutes.
const reviewWait = time.Second

// beginReview marks the bundle's review as unfinished before the first launch.
// An agent writes its file early and improves it, so a file that is there says
// nothing about whether the reviewer was done. The phases of two finders have
// the execution's own record for this.
func (st *state) beginReview(args *launchArgs) *core.RefusalError {
	if args.begun != nil || args.abs != filepath.Join(args.bundleRoot(), reviewFile) {
		return nil
	}
	begun := &begun{
		before: readcommon.ReviewUnfinished(args.dir), at: core.NowUTC(st.now()), state: readcommon.BundleState(args.bundleRoot()),
	}
	if err := readcommon.WriteUnfinished(args.dir, &readcommon.Unfinished{Agent: args.def.Name, StartedAt: begun.at}); err != nil {
		return st.refuse(codeRecordFailed, err.Error())
	}
	args.begun = begun
	return nil
}

// endReview removes the mark after a clean end only, and otherwise writes down
// what ended the reviewer. A run whose agent never started changed nothing. One
// whose agent wrote nothing still leaves the mark: nothing in the bundle shows
// that a file from before was finished, or that it is about this head.
func (st *state) endReview(ctx context.Context, args *launchArgs, resp *core.RunResponse, ref *core.RefusalError,
) (*core.RunResponse, *core.RefusalError) {
	if args.begun == nil {
		return resp, ref
	}
	if ref != nil && !slices.Contains(judged, ref.Code) {
		st.keepMark(args, ref)
		return resp, ref
	}
	// A fetch holds this lock until the bundle is whole, and the lock is free
	// again when it is killed, so the state that is compared is the one that stays.
	unlock, err := readcommon.LockBundle(context.WithoutCancel(ctx), args.bundleRoot(), fetchWait)
	if err != nil {
		moved := st.refuse(codeStaleArtifact, core.Msgf("cannot tell whether %s was fetched again while %s was at work: %v; "+
			"run the review again", args.bundle, args.def.Name, err))
		st.keepMark(args, moved)
		return nil, moved
	}
	defer unlock()
	if readcommon.BundleState(args.bundleRoot()) != args.begun.state {
		moved := st.refuse(codeStaleArtifact, core.Msgf("%s was fetched again while %s was at work, so its review is about an "+
			"earlier state of the change; run the review again", args.bundle, args.def.Name))
		st.keepMark(args, moved)
		return nil, moved
	}
	return st.dropMark(args, resp, ref)
}

// fetchWait is how long the end of a review waits for a fetch of its bundle.
const fetchWait = 2 * time.Minute

func (st *state) dropMark(args *launchArgs, resp *core.RunResponse, ref *core.RefusalError,
) (*core.RunResponse, *core.RefusalError) {
	if ref != nil {
		st.clearMark(args)
		return resp, ref
	}
	if err := readcommon.ClearUnfinished(args.dir); err != nil {
		return nil, st.refuse(codeRecordFailed, err.Error())
	}
	return resp, nil
}

func (st *state) keepMark(args *launchArgs, ref *core.RefusalError) {
	before := args.begun.before
	switch {
	case !args.ran && before == nil:
		st.clearMark(args)
	case !args.ran:
		st.noteUnfinished(args, before)
	default:
		reason, _, _ := strings.Cut(ref.Message, newline)
		st.noteUnfinished(args, &readcommon.Unfinished{
			Agent: args.def.Name, StartedAt: args.begun.at, EndedAt: core.NowUTC(st.now()),
			Code: ref.Code, Reason: reason,
		})
	}
}

func (st *state) clearMark(args *launchArgs) {
	if err := readcommon.ClearUnfinished(args.dir); err != nil {
		st.warn(core.Msgf("%v", err))
	}
}

func (st *state) noteUnfinished(args *launchArgs, why *readcommon.Unfinished) {
	if err := readcommon.WriteUnfinished(args.dir, why); err != nil {
		st.warn(core.Msgf("%v", err))
	}
}
