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
	decision, _ := readcommon.DecisionOf(m)
	switch {
	case readcommon.StatusOf(m) == statusOpen:
		st.followRename(m)
		st.found[m] = st.locate(m)
	case aboutFile(m, &decision):
		why := st.fileMoved(m, &decision, delta)
		st.followRename(m)
		st.keep(m, &decision, st.locate(m), why)
	default:
		st.followRename(m)
		located, why := st.locate(m), ""
		if !located {
			why = st.linesMoved(m, &decision)
		}
		st.keep(m, &decision, located, why)
	}
	if !st.found[m] {
		m.Delete(fieldProposal)
	}
}

// keep lets a decision stand unless there is a why not. One that stands was
// made about this code, so its lines are here even if nothing noted where.
func (st *state) keep(m *jq.Obj, decision *readcommon.Decision, located bool, why string) {
	st.found[m] = located || why == ""
	if why != "" {
		st.reopen(m, decision, why)
	}
}

func (st *state) followRename(m *jq.Obj) {
	path := jq.StrOf(readcommon.FieldOf(m, fieldPath))
	if now := st.code.renames[path]; now != "" && st.versionOf(m, path) == reviewstate.NoFile {
		m.Set(fieldPath, now)
	}
}

// aboutFile reports a decision about the whole file. Every other one is about
// the lines of the finding, if it has any.
func aboutFile(m *jq.Obj, decision *readcommon.Decision) bool {
	return readcommon.StatusOf(m) == outcomeAddressed || decision.State != "" && core.PlaceOf(m) == nil
}

func (st *state) versionOf(m *jq.Obj, path string) string {
	return st.code.text(path, rowOf(m).Side).Version
}

// fileMoved says why a decision about a file does not count any more, or "".
func (st *state) fileMoved(m *jq.Obj, decision *readcommon.Decision, delta map[string]bool) string {
	path := jq.StrOf(readcommon.FieldOf(m, fieldPath))
	switch {
	case path == "", decision.State != "" && decision.State == st.reviewed():
		return ""
	case decision.State != "" && decision.File != st.versionOf(m, path):
		return path + " changed after this was closed"
	case decision.State != "", st.seenAtHead(m):
		return ""
	case delta == nil:
		return msgOldDecision
	case delta[path]:
		return noteDeltaTouched
	}
	return ""
}

// linesMoved is fileMoved for lines that are not found any more.
func (st *state) linesMoved(m *jq.Obj, decision *readcommon.Decision) string {
	path := jq.StrOf(readcommon.FieldOf(m, fieldPath))
	switch {
	case path == "", core.PlaceOf(m) == nil && st.seenAtHead(m):
		return ""
	case core.PlaceOf(m) == nil:
		return msgOldDecision
	case decision.State != "" && decision.State == st.reviewed():
		return ""
	}
	return "the lines it is about changed in " + path + ", or read like others there"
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
	event.Set(readcommon.KeyDecisionFile, st.versionOf(entry, path))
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
