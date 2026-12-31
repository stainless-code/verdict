package run

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/coverage"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/readcommon"
)

type begun struct {
	before *readcommon.Unfinished
	// finished is the digest of a finished review that was there, else "".
	finished string
	at       string
}

// judged are the refusals about what a review says. Its reviewer has ended by
// itself, so what it wrote is a review, and `record` judges it once more.
var judged = []string{recordcore.CodeBadReviewInput, codeRepairExhausted, coverage.CodeIncomplete, core.CodeReviewInsufficient}

// beginReview marks the bundle's review as unfinished before the first launch.
// An agent writes its file early and improves it, so a file that is there says
// nothing about whether the reviewer was done. The phases of two finders have
// the execution's own record for this.
func (st *state) beginReview(args *launchArgs) *core.RefusalError {
	if args.begun != nil || args.abs != filepath.Join(args.bundleRoot(), reviewFile) {
		return nil
	}
	begun := &begun{before: readcommon.ReviewUnfinished(args.dir), at: core.NowUTC(st.now())}
	if err := readcommon.WriteUnfinished(args.dir, &readcommon.Unfinished{Agent: args.def.Name, StartedAt: begun.at}); err != nil {
		return st.refuse(codeRecordFailed, err.Error())
	}
	if begun.before == nil {
		begun.finished = reviewDigest(args)
	}
	args.begun = begun
	return nil
}

// reviewDigest is "" when there is no review that can be read.
func reviewDigest(args *launchArgs) string {
	raw, ok := crashReviewBytes(args.bundleRoot(), args.abs)
	if !ok {
		return ""
	}
	return shaHex(raw)
}

// untouched reports a finished review that the unfinished reviewer left as it
// was. Nobody may be left who could still write to it.
func (a *launchArgs) untouched() bool {
	return a.over && a.begun.finished != "" && a.begun.finished == reviewDigest(a)
}

// endReview removes the mark after a clean end only, and otherwise writes down
// what ended the reviewer. A run whose agent never started changed nothing, and
// one whose agent wrote nothing takes no finished review away.
func (st *state) endReview(args *launchArgs, resp *core.RunResponse, ref *core.RefusalError,
) (*core.RunResponse, *core.RefusalError) {
	switch {
	case args.begun == nil:
	case ref == nil:
		if err := readcommon.ClearUnfinished(args.dir); err != nil {
			return nil, st.refuse(codeRecordFailed, err.Error())
		}
	case slices.Contains(judged, ref.Code):
		st.clearMark(args)
	default:
		st.keepMark(args, ref)
	}
	return resp, ref
}

func (st *state) keepMark(args *launchArgs, ref *core.RefusalError) {
	before := args.begun.before
	switch {
	case !args.ran && before == nil:
		st.clearMark(args)
	case !args.ran:
		st.noteUnfinished(args, before)
	case args.untouched():
		if st.clearMark(args) {
			st.warn(core.Msgf("this reviewer did not finish and wrote nothing: the earlier review in %s is unchanged "+
				"and still counts", args.artifact))
		}
	default:
		reason, _, _ := strings.Cut(ref.Message, newline)
		st.noteUnfinished(args, &readcommon.Unfinished{
			Agent: args.def.Name, StartedAt: args.begun.at, EndedAt: core.NowUTC(st.now()),
			Code: ref.Code, Reason: reason,
		})
	}
}

func (st *state) clearMark(args *launchArgs) bool {
	err := readcommon.ClearUnfinished(args.dir)
	if err != nil {
		st.warn(core.Msgf("%v", err))
	}
	return err == nil
}

func (st *state) noteUnfinished(args *launchArgs, why *readcommon.Unfinished) {
	if err := readcommon.WriteUnfinished(args.dir, why); err != nil {
		st.warn(core.Msgf("%v", err))
	}
}
