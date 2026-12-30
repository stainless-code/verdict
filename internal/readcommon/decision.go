package readcommon

import (
	"cmp"
	"context"
	"slices"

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
)

// Keys a triage event carries for the code it was made on.
const (
	KeyDecisionState = "state"
	KeyDecisionFile  = "file"
)

const actorHuman = "human"

// Decision is what last closed a finding: who, when, why, and on which code.
type Decision struct {
	At, Actor, Status, Note string
	// State is what the bundle reviewed then, as [Bundle.Reviewed] names it,
	// and File the version of the finding's file in it, as [FileVersion] does.
	// Both are "" on an entry an older build closed.
	State, File string
	// ReportedAgain is when a later review reported the closed finding, or "".
	ReportedAgain string
}

// DecisionOf reads the decision a closed finding stands on. ok is false for an
// open finding and for one whose history holds none.
func DecisionOf(entry any) (decision Decision, ok bool) {
	status := StatusOf(entry)
	if status == "" || status == StatusOpen {
		return Decision{}, false
	}
	for _, event := range jq.Elements(FieldOf(entry, "history")) {
		text := func(key string) string { return jq.StrOf(FieldOf(event, key)) }
		switch text("event") {
		case EventTriaged, EventAddressed:
			decision, ok = Decision{
				At: text("at"), Actor: text("actor"), Status: status, Note: text("note"),
				State: text(KeyDecisionState), File: text(KeyDecisionFile),
			}, true
		case EventReportedAgain:
			decision.ReportedAgain = text("at")
		}
	}
	return decision, ok
}

// Explain says who closed the finding, when and why, for a reader who asks
// what a passing gate rests on.
func (d *Decision) Explain() string {
	who := "the reviewing agent"
	switch d.Actor {
	case actorHuman:
		who = "a person"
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
	if runner == nil {
		runner = coreexec.Runner{}
	}
	bundle := OpenBundle(dir)
	base := cmp.Or(bundle.Base(), JSONStr(dir+sourceFile, keyBase))
	rev := bundle.Head()
	if rev == "" {
		if version := uncommittedVersion(dir, path); version != "" {
			return version
		}
		rev = base
	}
	git := reviewstate.Git{Cmdr: runner, Root: root}
	if version, err := git.At(ctx, rev, path); rev != "" && err == nil {
		return version
	}
	return shownVersion(dir, path, base)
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
