package verifycore

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storelock"
)

const (
	// HistoryFile is the tool-only record of every verify run in the bundle.
	HistoryFile   = "verify-history.json"
	historySchema = "1"
	// historyPerCheck is how many runs one check (the patch path, or one deep
	// group) keeps.
	historyPerCheck  = 20
	codeCorruptStore = "corrupt-store"
)

// history reads the bundle's run history through the pinned root: empty when
// there is none, and a refusal when the file exists but cannot be read, so a
// damaged history is never overwritten with a shorter one.
func (b *bundleHandle) history() (core.VerifyHistory, *core.RefusalError) {
	h := core.VerifyHistory{SchemaVersion: historySchema, Runs: []core.VerifyRun{}}
	raw, err := b.read(HistoryFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return h, nil
	case err != nil:
		return h, b.corruptHistory(err.Error())
	case len(raw) > bundleReadCap:
		return h, b.corruptHistory(fmt.Sprintf("larger than %d bytes", bundleReadCap))
	}
	if problem := decodeStrict(raw, &h); problem != "" {
		return h, b.corruptHistory(problem)
	}
	if h.SchemaVersion != historySchema {
		return h, b.corruptHistory(fmt.Sprintf("schema_version %q, want %s", h.SchemaVersion, historySchema))
	}
	if i := slices.IndexFunc(h.Runs, func(r core.VerifyRun) bool { return !readableRun(&r) }); i >= 0 {
		return h, b.corruptHistory(fmt.Sprintf("run %d has no command or tree, or an unknown status or sandbox", i+1))
	}
	return h, nil
}

// readableRun holds a row to what --rerun reads from it. A stale row of a
// group the plan no longer has ran on no tree.
func readableRun(r *core.VerifyRun) bool {
	if r.Command == "" || !knownMechanism(r.SandboxMechanism) {
		return false
	}
	switch r.Status {
	case core.VerifyFreshPass, core.VerifyFail:
		return r.Tree != ""
	case core.VerifyStale:
		return true
	}
	return false
}

func (b *bundleHandle) corruptHistory(problem string) *core.RefusalError {
	return &core.RefusalError{Code: codeCorruptStore, Message: core.Msgf(
		"verify history %s/%s is unreadable (%s) — move the file aside, then re-run", b.dir, HistoryFile, problem)}
}

// appendHistory adds one run under the history's lock, so parallel group
// validations of one bundle never lose each other's rows.
func (st *state) appendHistory(ctx context.Context, b *bundleHandle, run *core.VerifyRun) *core.RefusalError {
	// The run happened, so a canceled context still records it.
	unlock, err := storelock.AcquireContext(context.WithoutCancel(ctx),
		filepath.Join(b.dir, HistoryFile), storelock.DefaultWait)
	if err != nil {
		return b.unwritten(err)
	}
	defer unlock()
	if ref := b.unchanged(); ref != nil {
		return ref
	}
	h, ref := b.history()
	if ref != nil {
		return ref
	}
	h.Runs = append(h.Runs, *run)
	raw, dropped, problem := capHistory(&h)
	if problem != "" {
		return b.unwritten(errors.New(problem))
	}
	if err := atomic.WriteFileIn(b.root, HistoryFile, raw); err != nil {
		return b.unwritten(err)
	}
	st.warnDropped(dropped, h.Dropped)
	return nil
}

// warnDropped says what the caps removed on this append, and in all.
func (st *state) warnDropped(dropped, inAll int) {
	if dropped == 0 {
		return
	}
	noun := "runs"
	if dropped == 1 {
		noun = "run"
	}
	st.warn(fmt.Sprintf("%s dropped %d older %s, %d in all: it keeps the newest %d per check, under 1 MiB",
		HistoryFile, dropped, noun, inAll, historyPerCheck))
}

func (b *bundleHandle) unwritten(err error) *core.RefusalError {
	return &core.RefusalError{Code: codeVerifyFailed, Message: core.Msgf(
		"could not write %s/%s: %v", b.dir, HistoryFile, err)}
}

// capHistory drops the oldest runs past the per-check count, and then past the
// size verify can read back, and renders the result. It never drops the row
// just appended nor a check's newest executed run, which --rerun replays.
// problem says why it cannot.
func capHistory(h *core.VerifyHistory) (raw []byte, dropped int, problem string) {
	runs, droppable := capPerCheck(h.Runs, keptRows(h.Runs))
	appended, total := len(h.Runs), h.Dropped+len(h.Runs)
	for {
		h.Runs, h.Dropped = runs, total-len(runs)
		raw, err := jq.MarshalIndent(h, "", "  ")
		if err != nil {
			return nil, 0, err.Error()
		}
		if len(raw) < bundleReadCap {
			return append(raw, '\n'), appended - len(runs), ""
		}
		i := slices.Index(droppable, true)
		if i < 0 {
			return nil, 0, fmt.Sprintf("the runs it must keep exceed %d bytes; move the file aside", bundleReadCap)
		}
		runs, droppable = slices.Delete(runs, i, i+1), slices.Delete(droppable, i, i+1)
	}
}

// capPerCheck drops each check's oldest rows past historyPerCheck, and says
// which of the rest may still go.
func capPerCheck(all []core.VerifyRun, keep map[int]bool) (runs []core.VerifyRun, droppable []bool) {
	count := map[string]int{}
	for i := range all {
		count[all[i].Group]++
	}
	for i := range all {
		if group := all[i].Group; count[group] > historyPerCheck && !keep[i] {
			count[group]--
			continue
		}
		runs, droppable = append(runs, all[i]), append(droppable, !keep[i])
	}
	return runs, droppable
}

// keptRows marks the rows no cap may drop.
func keptRows(runs []core.VerifyRun) map[int]bool {
	keep := map[int]bool{len(runs) - 1: true}
	seen := map[string]bool{}
	for i := len(runs) - 1; i >= 0; i-- {
		if r := &runs[i]; r.Status != core.VerifyStale && !seen[r.Group] {
			seen[r.Group], keep[i] = true, true
		}
	}
	return keep
}
