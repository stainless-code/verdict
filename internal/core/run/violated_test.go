package run

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	"github.com/stainless-code/verdict/internal/jq"
)

const violatedRows = `,"spec_checks":[{"item":"The caller gets\n::error::a new line","status":"violated",` +
	`"evidence":{"path":"a.go","line":1,"quote":"new line 1"}},{"item":"Old callers work","status":"violated",` +
	`"evidence":{"path":"a.go","line":1,"quote":"new line 1"}},{"item":"It is fast","status":"met",` +
	`"evidence":{"path":"a.go","line":1,"quote":"new line 1"}}]}`

func violatedReview(findings string) string {
	return `{"schema_version":"1","summary":"Read.","findings":[` + findings + `],` + fixtureReceipts + violatedRows
}

func pointWarnings(warnings []string) []string {
	return slices.DeleteFunc(slices.Clone(warnings), func(w string) bool {
		return !strings.Contains(w, "a reviewer says this point of the issue is not met: ")
	})
}

// The review is complete and has to be posted, so the run hands it on and
// says what the gate will say.
func TestTwoReviewersHandOnAPointTheyCallViolated(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	commander.finderDoc = violatedReview("")
	resp, ref := TwoFinders(t.Context(), req)
	if ref != nil {
		t.Fatalf("refused: %v", ref)
	}
	got := pointWarnings(resp.Warnings)
	if len(got) != 2 || !strings.Contains(got[0], "not met: The caller gets ::error::a new line — the review is complete, but "+
		"gate and post --approve say no") || !strings.Contains(got[1], "not met: Old callers work — ") {
		t.Errorf("warnings = %q, want one line for each point", resp.Warnings)
	}
	if resp.Data.Execution.Status != statusComplete || resp.Next == "" || !strings.HasSuffix(resp.Data.Artifact, reviewFile) {
		t.Errorf("data = %+v, next = %q, want a finished review", resp.Data, resp.Next)
	}
	if execution := panelcore.CheckExecution(commander.dir, nil); !execution.SpecOnly() || execution.Problem() == "" {
		t.Errorf("execution = %q, want the no kept for the verbs that decide", execution.Problem())
	}
}

func TestAViolatedPointExcusesNothingElse(t *testing.T) {
	t.Parallel()
	misquoted := `{"path":"a.go","line":1,"side":"RIGHT","severity":"important","confidence":"high","rigor":"walked",` +
		`"claim":"Changed value breaks the caller.","quote":"no such line"}`
	for name, set := range map[string]func(*core.RunRequest, *phaseCommander){
		"a reviewer failed":   func(_ *core.RunRequest, p *phaseCommander) { p.fail = true },
		"a misquoted finding": func(_ *core.RunRequest, p *phaseCommander) { p.finderDoc = violatedReview(misquoted) },
		"a finding in dispute": func(_ *core.RunRequest, p *phaseCommander) {
			p.finderDoc, p.firstCheckerVerdict = violatedReview(strings.Replace(misquoted, "no such line", "new line 1", 1)), "refuted"
		},
		"no coverage, required": func(r *core.RunRequest, _ *phaseCommander) { r.RequireCoverage = true },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertStillRefused(t, set)
		})
	}
}

func assertStillRefused(t *testing.T, set func(*core.RunRequest, *phaseCommander)) {
	t.Helper()
	req, commander := coordinatorFixture(t)
	commander.finderDoc = violatedReview("")
	set(req, commander)
	resp, ref := TwoFinders(t.Context(), req)
	if ref == nil {
		t.Fatalf("the run ended with a yes: %+v", resp)
	}
	if len(pointWarnings(resp.Warnings)) != 0 {
		t.Errorf("warnings = %q, want no word of a complete review", resp.Warnings)
	}
}

func TestAViolatedPointExcusesNoGapInTheMergedReview(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	commander.finderDoc = violatedReview("")
	if _, ref := TwoFinders(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	base := readPhaseObject(t, filepath.Join(commander.dir, reviewFile))
	checkValidateAggregate(t, req, commander.dir, base, validateAggregateCase{
		mutate:   func(_ *testing.T, review *jq.Obj) { review.Delete("receipts") },
		wantCode: "review-insufficient", wantMessage: "evidence error(s)",
	})
}
