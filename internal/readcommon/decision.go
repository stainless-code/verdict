package readcommon

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/reviewstate"
)

// History events that a closed finding is explained from.
const (
	EventTriaged       = "triaged"
	EventAddressed     = "addressed"
	EventReportedAgain = "reported-again"
	EventProposed      = "proposed"
	eventReopened      = "reopened"
	eventValidation    = "validation"
)

// Keys a triage event carries for the code it was made on.
const (
	KeyDecisionState = "state"
	KeyDecisionFile  = "file"
	KeyDecisionLines = "lines"
	keyAt            = "at"
	keyEvent         = "event"
	keyHistory       = "history"
	// KeyRaisedTo is on a reopened event that a higher severity caused.
	KeyRaisedTo = "severity"
)

// ActorMCP decided through the MCP server, which an agent can call as well.
const ActorMCP = "mcp"

const (
	actorHuman = "human"
	actorAgent = "agent"
)

// Decision is what last closed a finding: who, when, why, and on which code.
type Decision struct {
	At, Actor, Status, Note string
	// State is what the bundle reviewed then, as [Bundle.Reviewed] names it,
	// and File the version of the finding's file in it, as [FileVersion] does.
	// Both are "" on an entry an older build closed.
	State, File string
	// ReportedAgain is when a later review reported the closed finding, or "".
	ReportedAgain string
	// Lines says that it is about the finding's lines, wherever they are, and not
	// about that version of the file alone.
	Lines bool
}

// DecisionOf reads the decision a closed finding stands on. ok is false for an
// open finding and for one whose history holds none.
func DecisionOf(entry any) (decision Decision, ok bool) {
	status := StatusOf(entry)
	if status == "" || status == StatusOpen {
		return Decision{}, false
	}
	for _, event := range jq.Elements(FieldOf(entry, keyHistory)) {
		text := func(key string) string { return jq.StrOf(FieldOf(event, key)) }
		switch text(keyEvent) {
		case EventTriaged, EventAddressed:
			decision, ok = Decision{
				At: text(keyAt), Actor: text("actor"), Status: status, Note: text("note"),
				State: text(KeyDecisionState), File: text(KeyDecisionFile), Lines: FieldOf(event, KeyDecisionLines) == true,
			}, true
		case EventReportedAgain:
			decision.ReportedAgain = text(keyAt)
		}
	}
	return decision, ok
}

// DecideLines makes the decision that closed the finding one about its lines.
func DecideLines(entry any) {
	events := jq.Elements(FieldOf(entry, keyHistory))
	for _, event := range slices.Backward(events) {
		if m, ok := event.(*jq.Obj); ok && FieldOf(m, keyEvent) == EventTriaged {
			m.Set(KeyDecisionLines, true)
			return
		}
	}
}

func withProposals(entries []any) []any {
	for _, entry := range entries {
		ProposeAgentDecision(entry)
	}
	return entries
}

// ProposeAgentDecision turns a decision of the reviewing agent, which an older
// version counted, into the proposal it is now, and reports whether there was
// one. Only a person or a receipt closes a finding.
func ProposeAgentDecision(entry any) bool {
	m, ok := entry.(*jq.Obj)
	status := jq.StrOf(FieldOf(entry, "status"))
	if !ok || status == "" || status == StatusOpen || FieldOf(entry, "triagedBy") != actorAgent {
		return false
	}
	m.Set("proposal", jq.NewObj("status", status, "rationale", jq.StrOf(FieldOf(m, "rationale")), "at", jq.StrOf(FieldOf(m, "triagedAt"))))
	m.Set("status", StatusOpen)
	m.Set("rationale", "")
	m.Delete("triagedAt")
	m.Delete("triagedBy")
	return true
}

// OpenedSince is when a person, or a report with a higher severity, opened the
// finding, or "" for one that is closed or open for another reason. What was
// checked before that does not close it again.
func OpenedSince(entry any) string {
	if StatusOf(entry) != StatusOpen {
		return ""
	}
	since := ""
	for _, event := range jq.Elements(FieldOf(entry, keyHistory)) {
		switch FieldOf(event, keyEvent) {
		case EventTriaged:
			since = jq.StrOf(FieldOf(event, keyAt))
		case EventAddressed:
			since = ""
		case eventReopened:
			since = ""
			if FieldOf(event, KeyRaisedTo) != nil {
				since = jq.StrOf(FieldOf(event, keyAt))
			}
		}
	}
	return since
}

// SeverityLabel names a severity to a reader.
func SeverityLabel(severity any) string {
	if severity == nil {
		return "a finding without a severity"
	}
	return jq.R(severity)
}

// DecidedLower says that a finding was closed for less than is reported now.
func DecidedLower(was, now any) string {
	return "decided as " + SeverityLabel(was) + ", now " + SeverityLabel(now)
}

// Lowered is what the validation pass did to the severity of a finding.
type Lowered struct{ At, From, Note string }

// LoweredOf reads the highest severity that validation took from a finding. ok
// is false for one that nothing lowered, or that is as high again.
func LoweredOf(entry any) (lowered Lowered, ok bool) {
	least := core.GateRank(FieldOf(entry, "severity"))
	for _, event := range jq.Elements(FieldOf(entry, keyHistory)) {
		if FieldOf(event, keyEvent) != eventValidation {
			continue
		}
		note := jq.StrOf(FieldOf(event, "note"))
		from, _, named := strings.Cut(note, " → ")
		if !named {
			from = "critical"
		}
		if rank := core.GateRank(from); rank < least {
			least, ok = rank, true
			lowered = Lowered{At: jq.StrOf(FieldOf(event, keyAt)), From: from, Note: note}
		}
	}
	return lowered, ok
}

// Explain says who closed the finding, when and why, for a reader who asks
// what a passing gate rests on.
func (d *Decision) Explain() string {
	who := "the reviewing agent"
	switch d.Actor {
	case actorHuman:
		who = "a person"
	case ActorMCP:
		who = "a call through MCP"
	case "revalidator":
		who = "a verify receipt"
	}
	return "closed as " + d.Status + " by " + who + ", " + d.At + ": " + d.Note
}

// FileVersion names the version of path that the bundle in dir reviewed, by its
// mode and blob id, so the same file reads the same after a commit, on another
// base, and in a diff that does not show it. Where git cannot tell, as for a
// pull request whose commits are not here, it is a digest of what the diff
// shows, or the base commit when the diff does not show the file. That one
// changes more often than the file does, never less.
func FileVersion(ctx context.Context, runner core.Commander, root, dir, path string) string {
	bundle := OpenBundle(dir)
	base := cmp.Or(bundle.Base(), JSONStr(dir+sourceFile, keyBase))
	rev := bundle.Head()
	if rev == "" {
		if version := uncommittedVersion(dir, path); version != "" {
			return version
		}
		rev = base
	}
	git := reviewstate.Git{Cmdr: commander(runner), Root: root}
	if version, err := git.At(ctx, rev, path); rev != "" && err == nil {
		return version
	}
	return shownVersion(dir, path, base)
}

// FetchedCode is the code of path that the bundle in dir holds, nil when
// nothing says which state that is.
func FetchedCode(ctx context.Context, runner core.Commander, root, dir, path string) *core.ReviewedCode {
	state := OpenBundle(dir).Reviewed()
	if state == "" || path == "" {
		return nil
	}
	return &core.ReviewedCode{State: state, File: FileVersion(ctx, runner, root, dir, path)}
}

// CommitVersion is the version of path in the state that a review read, and ""
// when that was no commit or git does not have it. A review that had no commits
// to read knew the file by what its diff showed; this tells it once they came.
func CommitVersion(ctx context.Context, runner core.Commander, root, state, path string) string {
	if state == "" || strings.Contains(state, ":") {
		return ""
	}
	version, err := reviewstate.Git{Cmdr: commander(runner), Root: root}.At(ctx, state, path)
	if err != nil {
		return ""
	}
	return version
}

// BaseVersion is [FileVersion] for the side that was there before the change.
func BaseVersion(ctx context.Context, runner core.Commander, root, dir, path string) string {
	base := cmp.Or(OpenBundle(dir).Base(), JSONStr(dir+sourceFile, keyBase))
	if base == "" {
		return ""
	}
	version, err := reviewstate.Git{Cmdr: commander(runner), Root: root}.At(ctx, base, path)
	if err != nil {
		return shownVersion(dir, path, base)
	}
	return version
}

// FileContent is the text of path in a version that [FileVersion] or
// [BaseVersion] named, and false when nothing here holds it.
func FileContent(ctx context.Context, runner core.Commander, root, version, path string) (string, bool) {
	return reviewstate.Git{Cmdr: commander(runner), Root: root}.Content(ctx, version, path)
}

func commander(runner core.Commander) core.Commander {
	if runner == nil {
		return coreexec.Runner{}
	}
	return runner
}

// uncommittedVersion is "" for a file that the review read from the base.
func uncommittedVersion(dir, path string) string {
	state, _ := (&checkout{dir: dir}).recorded()
	if state == nil {
		return ""
	}
	return state.Version(path)
}

func shownVersion(dir, path, base string) string {
	diff, err := noblock.ReadFile(dir + bundledDiff)
	if err != nil {
		return ""
	}
	_, sections := hunks.Sections(string(diff))
	for _, section := range sections {
		if names := hunks.SectionNames(section); slices.Contains(names.All(), path) {
			return "diff " + hashOf([]byte(section))
		}
	}
	return "base " + base
}
