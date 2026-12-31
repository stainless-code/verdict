package run

import (
	"context"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/agentusage"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
)

const againNote = "\n\nAn earlier launch for this same task ended without writing %s. Write that file with your " +
	"file tool before you finish.\n"

// spawnForFile launches the agent for the one file it must write, and launches
// it once more when it exits 0 without. That is a slip an agent makes, a wrong
// path or an answer in the chat, and the next launch rarely repeats it. A
// reviewer gets one such launch over all its rounds. A file that is wrong gets
// none: the repair rounds are for that.
func (st *state) spawnForFile(ctx context.Context, args *launchArgs, rec *launcher, prompt string, launched time.Time,
) (spawned, *core.RefusalError, error) {
	args.again = false // what an error says of a second launch is about this round
	if ref := st.beginReview(args); ref != nil {
		return spawned{}, ref, nil
	}
	out, err := st.spawnCounted(ctx, args, rec, prompt)
	if ref := args.checkpoint(); ref != nil {
		return out, ref, err
	}
	if args.againAsked || !st.leftNoFile(ctx, args, out, err, launched) {
		return out, nil, err
	}
	args.againAsked = true
	left := core.Msgf("%s exited 0 but wrote no %s%s", args.def.Name, args.artifact, core.Trusted(st.denied(args, out)))
	if ref := st.admitAgain(ctx, args); ref != nil {
		st.warn(core.Msgf("%s; it is not started again: %s", core.Trusted(left), ref.Message))
		return out, nil, err
	}
	st.warn(core.Msgf("%s; starting it once more", core.Trusted(left)))
	args.again = true
	out, err = st.spawnCounted(ctx, args, rec, prompt+strings.Replace(againNote, "%s", args.artifact, 1))
	return out, args.checkpoint(), err
}

func (st *state) spawnCounted(ctx context.Context, args *launchArgs, rec *launcher, prompt string) (spawned, error) {
	out, err := st.spawnAgent(ctx, args, prompt)
	args.ran = args.ran || !neverStarted(out.res, err)
	args.over = err == nil && out.res != nil && !out.res.Unended
	st.recordSpend(args, args.launches, out, err)
	st.maybeSalvage(ctx, args, rec, out, err)
	return out, err
}

func (st *state) leftNoFile(ctx context.Context, args *launchArgs, out spawned, err error, launched time.Time) bool {
	if st.drainDigest != "" || !salvageAllowed(ctx, out, err) || out.res.Unended {
		return false
	}
	art := inspectArtifact(args.abs, launched)
	return !art.exists || art.regular && !art.fresh
}

// admitNext counts a launch and asks whoever admits them, if anyone does.
func (st *state) admitNext(ctx context.Context, args *launchArgs) *core.RefusalError {
	args.launches++
	return st.admit(ctx, args.launches)
}

func (st *state) admitAgain(ctx context.Context, args *launchArgs) *core.RefusalError {
	if ref := st.monthLeft(ctx, args.target.evidence); ref != nil {
		st.meter.stop(ref)
		return ref
	}
	return st.admitNext(ctx, args)
}

// limitFirst is the refusal of a run that a limit kept from launching a
// reviewer again: what stopped the review is the limit, which a consent lifts,
// and ref is what is missing for it.
func (st *state) limitFirst(ref *core.RefusalError) *core.RefusalError {
	stopped := st.meter.stoppedBy()
	if ref == nil || stopped == nil || ref.Code == codeCanceled {
		return ref
	}
	first := *stopped
	first.Message = core.Msgf("%s\n%s", core.Trusted(stopped.Message), core.Trusted(ref.Message))
	return &first
}

// monthLeft refuses a further launch of a run that was admitted already, once
// what its agents have cost so far takes the month over the limit.
func (st *state) monthLeft(ctx context.Context, dir string) *core.RefusalError {
	if st.receiptID == "" || st.req.ConsentOverBudget {
		return nil
	}
	policy, ref := st.spawnPolicy(dir)
	if ref != nil || policy.MonthlyCap == "" {
		return ref
	}
	unlock, ref := st.acquireMonthlyLock(ctx)
	if ref != nil {
		return ref
	}
	defer unlock()
	if ref := st.noteSpentSoFar(ctx, dir); ref != nil {
		return ref
	}
	mtd := spend.AggregateMTD(readcommon.StateDir(st.req.RepoRootPath()), st.now())
	switch {
	case len(mtd.Unreadable) > 0:
		return readcommon.SpendUnreadable(mtd.Unreadable...)
	case spend.Exceeds(mtd.KnownUSD, policy.MonthlyCap):
		return st.refuse(codeSpendCapped, monthlyExceedsMessage(policy, mtd, "", mtd.KnownUSD))
	}
	return nil
}

func (st *state) noteSpentSoFar(ctx context.Context, dir string) *core.RefusalError {
	cost, ok := st.meter.total()
	if !ok {
		return nil
	}
	cost.partial = true
	defer st.meter.holdBooks()()
	return st.updateLedger(ctx, dir, func(ledger []any) []any {
		for _, row := range ledger {
			settleRow(row, st.receiptID, cost)
		}
		return ledger
	})
}

func twice(args *launchArgs) string {
	if args.again {
		return ", and neither did a second launch"
	}
	return ""
}

const (
	shownDenials  = 3
	shownCallHead = 60
	shownCallTail = 180
)

// denied says which tool calls the agent CLI refused, for the reader of a run
// that lacks its file: a path outside the review is the usual reason.
func (st *state) denied(args *launchArgs, out spawned) string {
	if out.tap == nil {
		return ""
	}
	denials := agentusage.Denials(out.tap)
	if len(denials) == 0 {
		return ""
	}
	calls := make([]string, 0, shownDenials)
	for _, call := range denials[:min(len(denials), shownDenials)] {
		calls = append(calls, shortCall(core.FoldLine(st.redact(args, call))))
	}
	return " (it was refused: " + strings.Join(calls, ", ") + ")"
}

// shortCall keeps both ends of a long call: the tool with the start of its
// path, and the file name.
func shortCall(call string) string {
	runes := []rune(call)
	if len(runes) <= shownCallHead+shownCallTail {
		return call
	}
	return string(runes[:shownCallHead]) + "…" + string(runes[len(runes)-shownCallTail:])
}
