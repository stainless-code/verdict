package reportcore_test

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
)

func passNoteFinding(sig, status, severity, rest string) string {
	entry := strings.Replace(categoryFinding(strings.Repeat(sig, 40), `"`+severity+`"`, `"logic"`), `"status":"open"`, `"status":"`+status+`"`, 1)
	return strings.Replace(entry, `"history":[]`, rest, 1)
}

// A pass names each finding of the tier that is no blocker for a reason other
// than a person's decision, and report says the same of it.
func TestPassNamesWhatItRestsOn(t *testing.T) {
	const (
		byMCP    = `"history":[{"at":"T1","event":"triaged","actor":"mcp","note":"fine"}]`
		byPerson = `"history":[{"at":"T1","event":"triaged","actor":"human","note":"fine"}]`
		lowered  = `"history":[{"at":"T2","event":"validation","actor":"validator","note":"critical → informational: Only a log line."}]`
		rejected = `"withheld":{"source":"validation","reason":"Not in the code.","at":"T3"},"history":[]`
	)
	req := fixture(t, "["+strings.Join([]string{
		passNoteFinding("a", "wont-fix", "important", byMCP),
		passNoteFinding("b", "wont-fix", "important", byPerson),
		passNoteFinding("c", "open", "informational", lowered),
		passNoteFinding("d", "open", "critical", rejected),
		passNoteFinding("e", "wont-fix", "informational", byMCP),
		passNoteFinding("f", "open", "informational", rejected),
	}, ",")+"]")
	const want = "; closed through MCP: notes.txt:2 (aaaaaaaa); lowered by validation: notes.txt:2 (cccccccc)" +
		"; rejected by validation: notes.txt:2 (dddddddd)"
	for category, notes := range map[string]string{"": want, "logic": " in logic" + want, "style": " in style"} {
		resp := runReportChecked(t, req, &reportcore.Flags{Check: "important", Category: category, Live: "skip"})
		dim := dimOf(t, resp, "findings")
		if dim.Status != "pass" || dim.Detail != "no open findings at-or-above important"+notes {
			t.Errorf("category %q: %s %q, want a pass with %q", category, dim.Status, dim.Detail, notes)
		}
	}
	human := strings.Join(runReportChecked(t, req, &reportcore.Flags{}).Human, "\n")
	wantLines(t, human,
		"closed as wont-fix by a call through MCP, T1: fine",
		"lowered by validation, T2: critical → informational: Only a log line.",
		"rejected by validation, T3: notes.txt:2 (dddddddd) — Not in the code.",
	)
	quiet := strings.Join(runReportChecked(t, req, &reportcore.Flags{IncludeWithheld: true}).Human, "\n")
	if strings.Contains(quiet, "rejected by validation") {
		t.Errorf("the quiet section names it already:\n%s", quiet)
	}
}

func wantLines(t *testing.T, text string, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains(text, line) {
			t.Errorf("report does not say %q:\n%s", line, text)
		}
	}
}

// A yes about a pull request names the files whose content its diff lacks.
func TestPassNamesWhatThePullRequestDoesNotShow(t *testing.T) {
	const pointer = "diff --git a/deploy.sh b/deploy.sh\n--- a/deploy.sh\n+++ b/deploy.sh\n@@ -0,0 +1,3 @@\n" +
		"+version https://git-lfs.github.com/spec/v1\n+oid sha256:7\n+size 9\n"
	req := fixture(t, "[]")
	flags := &reportcore.Flags{Check: "important", Live: "skip"}
	if note := runReportChecked(t, req, flags).Gate.Note; note != "" {
		t.Errorf("a review of text has the note %q", note)
	}
	writeFile(t, ".verdict/state/5101/full.diff", pointer)
	const want = "changed, but the review could not show the content: deploy.sh"
	if note := runReportChecked(t, req, flags).Gate.Note; note != want {
		t.Errorf("note %q, want %q", note, want)
	}
}

// Where nothing was there to review, no line may be read as "reviewed".
func TestPassSaysThatNothingWasReviewed(t *testing.T) {
	const want = "nothing was reviewed: every changed file is excluded from review"
	req := excludedOnly(t)
	resp := runReportChecked(t, req, &reportcore.Flags{Check: "important", Coverage: "require", Live: "skip"})
	if dim := dimOf(t, resp, "coverage"); dim.Status != "pass" || dim.Detail != want {
		t.Errorf("coverage: %s %q, want a pass with %q", dim.Status, dim.Detail, want)
	}
	if !resp.Gate.Passed || resp.Gate.Note != want {
		t.Errorf("passed %t with the note %q, want %q", resp.Gate.Passed, resp.Gate.Note, want)
	}
	resp = runReportChecked(t, req, &reportcore.Flags{Output: "report.md"})
	human, file := strings.Join(resp.Human, "\n"), string(resp.Output.Content)
	wantLines(t, human, want)
	wantLines(t, file, "\n\nNothing was reviewed: every changed file is excluded from review.\n\n")
	if strings.Contains(human, "checked 1 files") || strings.Contains(file, "What we checked") {
		t.Errorf("report calls a file checked that nobody looked at:\n%s\n%s", human, file)
	}
}

func excludedOnly(t *testing.T) core.ReadRequest {
	t.Helper()
	req := fixture(t, "[]")
	for name, body := range map[string]string{
		"full.diff":     "",
		"full.raw.diff": "diff --git a/vendor/x/a.go b/vendor/x/a.go\n",
		"excluded.json": `{"excluded":[{"path":"vendor/x/a.go","rule_id":"default:generated"}]}`,
		"PR.json":       `{"state":"OPEN","headRefOid":"` + storeHeadSHA + `","files":[{"path":"vendor/x/a.go","additions":1}]}`,
		"record.json": `{"schema_version":"1","status":"pr","head":"` + storeHeadSHA + `","coverage":{"total":0,"exempt":0},` +
			passingEvidence() + `}`,
	} {
		writeFile(t, ".verdict/state/5101/"+name, body)
	}
	return req
}
