package recordcore

import (
	"fmt"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/reviewstate"
)

const (
	noteDeltaTouched = "delta touched path"
	msgOldDecision   = "closed by an older verdict, which did not note the code"
	actorAgent       = "agent"
)

// loadDelta lists the paths that the fetched delta touches, nil without one.
func (st *state) loadDelta() map[string]bool {
	raw, err := noblock.ReadFile(st.dir + "/incremental.diff")
	if err != nil {
		return nil
	}
	return touchedPaths(string(raw))
}

// settle holds an earlier finding against the code that is reviewed now: where
// it is, and whether what closed it still counts.
func (st *state) settle(m *jq.Obj, delta map[string]bool) {
	touched := delta[jq.StrOf(readcommon.FieldOf(m, fieldPath))]
	st.followRename(m)
	located := st.locate(m)
	st.found[m] = located
	if readcommon.StatusOf(m) != statusOpen {
		st.settleClosed(m, located, delta != nil, touched)
	}
	st.noteReviewed(m, located)
	if !st.found[m] {
		m.Delete(fieldProposal)
	}
}

// settleClosed keeps a decision or ends it. One that stands was made about this
// code, so its lines are here even if nothing noted where.
func (st *state) settleClosed(m *jq.Obj, located, hasDelta, touched bool) {
	decision, _ := readcommon.DecisionOf(m)
	why := st.codeMoved(m, &decision, located)
	if decision.State == "" {
		why = st.oldDecisionMoved(m, located, hasDelta, touched)
	}
	switch {
	case why != "":
		st.reopen(m, &decision, why)
		return
	case located && decision.State != "" && readcommon.StatusOf(m) != outcomeAddressed:
		// The file is as it was then, and its lines are known by now.
		readcommon.DecideLines(m)
	}
	st.found[m] = true
}

func (st *state) followRename(m *jq.Obj) {
	path := jq.StrOf(readcommon.FieldOf(m, fieldPath))
	if now := st.code.renames[path]; now != "" && st.code.file(path) == reviewstate.NoFile {
		m.Set(fieldPath, now)
	}
}

// codeMoved says why a decision does not count any more, or "" while the code
// it is about is the same: the finding's lines, wherever they are, or the file
// as it was.
func (st *state) codeMoved(m *jq.Obj, decision *readcommon.Decision, located bool) string {
	path := jq.StrOf(readcommon.FieldOf(m, fieldPath))
	switch {
	case path == "", decision.State == st.reviewed(), decision.Lines && located, st.sameFile(decision, path):
		return ""
	case decision.Lines:
		return "the lines it is about changed in " + path + ", or read like others there"
	}
	return path + " changed after this was closed"
}

func (st *state) sameFile(decision *readcommon.Decision, path string) bool {
	now := st.code.file(path)
	if now == "" || decision.File == now {
		return now != ""
	}
	// Gone now, and not there then under this name, can be a file that was renamed.
	return now != reviewstate.NoFile && st.code.inCommit != nil && st.code.inCommit(decision.State, path) == now
}

// oldDecisionMoved is codeMoved for a decision that an older version made,
// which noted no code with it.
func (st *state) oldDecisionMoved(m *jq.Obj, located, hasDelta, touched bool) string {
	aboutFile := readcommon.StatusOf(m) == outcomeAddressed
	switch {
	case jq.StrOf(readcommon.FieldOf(m, fieldPath)) == "", st.seenAtHead(m), located && !aboutFile:
		return ""
	case !aboutFile || !hasDelta:
		return msgOldDecision
	case touched:
		return noteDeltaTouched
	}
	return ""
}

func (st *state) reviewed() string { return readcommon.OpenBundle(st.dir).Reviewed() }

// proposeAgentDecision opens a finding that an older version let the reviewing
// agent close, and keeps what the agent said as a proposal.
func (st *state) proposeAgentDecision(m *jq.Obj) {
	if !readcommon.ProposeAgentDecision(m) {
		return
	}
	st.reopen(m, &readcommon.Decision{}, "an older verdict let the reviewing agent close this; only a person can")
	st.warnProposal(m)
}

// propose notes how the reviewing agent would settle a finding. It stays as it
// is until a person runs verdict triage.
func (st *state) propose(m *jq.Obj, status, reason string) {
	m.Set(fieldProposal, jq.NewObj(fieldStatus, status, problemRationale, reason, fieldAt, st.now))
	st.warnProposal(m)
}

func (st *state) warnProposal(m *jq.Obj) {
	proposal := readcommon.FieldOf(m, fieldProposal)
	status := jq.StrOf(readcommon.FieldOf(proposal, fieldStatus))
	st.warn(fmt.Sprintf("the review proposes %s for %s (%s) — it stays %s until a person settles it: "+
		"verdict triage %s %s --sig %s --status %s --rationale \"<why>\"",
		status, entryLabel(m), core.FoldLine(jq.StrOf(readcommon.FieldOf(proposal, problemRationale))),
		readcommon.StatusOf(m), st.repo, st.pr, readcommon.Prefix(entrySig(m)), status))
}

// seenAtHead reports whether a review of this very commit reported the finding.
// Uncommitted work has a HEAD as well, but it is not what was reviewed.
func (st *state) seenAtHead(m *jq.Obj) bool {
	return readcommon.OpenBundle(st.dir).Head() != "" &&
		jq.StrOf(readcommon.FieldOf(m, fieldLastSeen)) == st.headShort
}

// stampCode notes on event the code that a decision about entry was made on.
func (st *state) stampCode(event, entry *jq.Obj) {
	reviewed := st.reviewed()
	path := jq.StrOf(readcommon.FieldOf(entry, fieldPath))
	if reviewed == "" || path == "" {
		return
	}
	event.Set(readcommon.KeyDecisionState, reviewed)
	event.Set(readcommon.KeyDecisionFile, st.code.file(path))
}

func (st *state) reopen(m *jq.Obj, decision *readcommon.Decision, note string) {
	m.Set(fieldStatus, statusOpen)
	m.Set(fieldHistory, appendHistory(m, jq.NewObj(
		fieldAt, st.now, fieldEvent, "reopened", fieldActor, "script", fieldNote, note, fieldSHA, st.headShort,
	)))
	if decision.At != "" {
		st.warn(fmt.Sprintf("%s is open again (%s). It was %s", entryLabel(m), note, decision.Explain()))
	}
}

// reopenHigher ends a decision that was made for a lower severity than the one
// reported now. It covers that severity and anything below.
func (st *state) reopenHigher(m *jq.Obj, held, now any) {
	if readcommon.StatusOf(m) == statusOpen || core.GateRank(now) >= core.GateRank(held) {
		return
	}
	decision, _ := readcommon.DecisionOf(m)
	st.reopen(m, &decision, readcommon.DecidedLower(held, now))
	history := jq.Elements(readcommon.FieldOf(m, fieldHistory))
	if event, ok := history[len(history)-1].(*jq.Obj); ok {
		event.Set(readcommon.KeyRaisedTo, core.TierValues[core.GateRank(now)])
	}
}

// noteRepeats says of every closed finding the review reports once more that it
// did. The decision stands; nobody should have to find that out by chance.
func (st *state) noteRepeats() {
	reviewed := readcommon.OpenBundle(st.dir).Reviewed()
	for _, m := range st.repeated {
		decision, closed := readcommon.DecisionOf(m)
		if !closed {
			continue
		}
		st.warn(fmt.Sprintf("%s is reported again, though it was %s — the decision stays; open it with: "+
			"verdict triage %s %s --sig %s --status open --rationale \"<why>\"",
			entryLabel(m), decision.Explain(), st.repo, st.pr, readcommon.Prefix(entrySig(m))))
		if decision.ReportedAgain == "" || lastEventState(m) != reviewed {
			m.Set(fieldHistory, appendHistory(m, jq.NewObj(
				fieldAt, st.now, fieldEvent, readcommon.EventReportedAgain, fieldActor, "script",
				fieldNote, "reported again after it was closed as "+decision.Status, fieldSHA, st.headShort,
				readcommon.KeyDecisionState, reviewed,
			)))
		}
	}
}

func lastEventState(m *jq.Obj) string {
	history := jq.Elements(readcommon.FieldOf(m, fieldHistory))
	if len(history) == 0 {
		return ""
	}
	return jq.StrOf(readcommon.FieldOf(history[len(history)-1], readcommon.KeyDecisionState))
}

func entrySig(m *jq.Obj) string {
	sig, _ := sigString(m)
	return sig
}

func entryLabel(m *jq.Obj) string {
	return core.FoldLine(readcommon.Locator(m)) + " (" + readcommon.Prefix(entrySig(m)) + ")"
}
