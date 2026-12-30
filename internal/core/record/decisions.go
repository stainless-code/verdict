package recordcore

import (
	"fmt"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const noteDeltaTouched = "delta touched path"

// autoReopen opens an addressed finding again when its file is no longer the
// one the decision was made on.
func (st *state) autoReopen() {
	var touched map[string]bool
	if raw, err := noblock.ReadFile(st.dir + "/incremental.diff"); err == nil {
		touched = touchedPaths(string(raw))
	}
	reviewed := readcommon.OpenBundle(st.dir).Reviewed()
	for _, e := range st.entries {
		if m, ok := e.(*jq.Obj); ok && readcommon.StatusOf(m) == outcomeAddressed {
			st.maybeReopen(m, reviewed, touched)
		}
	}
}

func (st *state) maybeReopen(m *jq.Obj, reviewed string, touched map[string]bool) {
	path := jq.StrOf(readcommon.FieldOf(m, fieldPath))
	decision, _ := readcommon.DecisionOf(m)
	switch {
	case path == "":
	case decision.State != "":
		if decision.State != reviewed && decision.File != st.fileVersion(path) {
			st.reopen(m, &decision, path+" changed after this was closed")
		}
	case st.seenAtHead(m):
	case touched != nil:
		if touched[path] {
			st.reopen(m, &decision, noteDeltaTouched)
		}
	default:
		// An older verdict closed it, and nothing says on which code.
		st.reopen(m, &decision, "closed by an older verdict, which did not note the code")
	}
}

// seenAtHead reports whether a review of this very commit reported the finding.
// Uncommitted work has a HEAD as well, but it is not what was reviewed.
func (st *state) seenAtHead(m *jq.Obj) bool {
	return readcommon.OpenBundle(st.dir).Head() != "" &&
		jq.StrOf(readcommon.FieldOf(m, fieldLastSeen)) == st.headShort
}

// stampCode notes on event the code that a decision about entry was made on.
func (st *state) stampCode(event, entry *jq.Obj) {
	reviewed := readcommon.OpenBundle(st.dir).Reviewed()
	path := jq.StrOf(readcommon.FieldOf(entry, fieldPath))
	if reviewed == "" || path == "" || st.fileVersion == nil {
		return
	}
	event.Set(readcommon.KeyDecisionState, reviewed)
	event.Set(readcommon.KeyDecisionFile, st.fileVersion(path))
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
