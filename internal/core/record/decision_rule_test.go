package recordcore_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	fetchcore "github.com/stainless-code/verdict/internal/core/fetch"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	triagecore "github.com/stainless-code/verdict/internal/core/triage"
	"github.com/stainless-code/verdict/internal/testkit"
)

// The rule of the manual's "Closing a finding", as a table: who decided what,
// what happened to the code since, and what the next review says. Every row is
// one file with one finding, and all of them go through one repository and the
// real fetch, record and triage. The answers come from the two lists below and
// not from the code under test.

// deciders, and what a decision of theirs counts for.
var deciders = map[string]string{
	"addressed": "file", "false-positive": "lines", "wont-fix": "lines", "deferred": "lines",
	"agent": "nothing", "nobody": "nothing",
}

const (
	ruleSlug = "local-rule"
	badLine  = "bad line"
	ruleBody = "one\ntwo\nthree\n" + badLine + "\nfour\nfive\nsix\n"
)

// changes of the code, and which decisions survive each.
var changes = []struct {
	name, body string
	survives   []string
	// line is where the bad line is afterwards, 0 when it is gone.
	line int
}{
	{name: "none", body: ruleBody, line: 4, survives: []string{"file", "lines"}},
	{name: "above", body: "minus one\nzero\n" + ruleBody, line: 6, survives: []string{"lines"}},
	{name: "below", body: ruleBody + "seven\n", line: 4, survives: []string{"lines"}},
	{name: "moved", body: strings.Replace(ruleBody, badLine+"\n", "", 1) + badLine + "\n", line: 7, survives: []string{"lines"}},
	{name: "copied", body: ruleBody + "seven\neight\n" + badLine + "\n", line: 4, survives: []string{"lines"}},
	{name: "edited", body: strings.Replace(ruleBody, badLine, "still a "+badLine, 1)},
	{name: "deleted", body: strings.Replace(ruleBody, badLine+"\n", "", 1)},
}

var nexts = []string{"silent", "again", "elsewhere", "lower", "higher"}

type ruleRow struct{ who, change, next string }

func (r ruleRow) path() string { return r.who + "." + r.change + "." + r.next + ".txt" }

func ruleRows() []ruleRow {
	var rows []ruleRow
	for who := range deciders {
		for _, change := range changes {
			for _, next := range nexts {
				rows = append(rows, ruleRow{who, change.name, next})
			}
		}
	}
	return rows
}

func (r ruleRow) finding(line int, severity string) string {
	return ruleFinding(r.path(), line, severity)
}

func ruleFinding(path string, line int, severity string) string {
	return sideFinding(path, "RIGHT", line, severity)
}

func sideFinding(path, side string, line int, severity string) string {
	return fmt.Sprintf(`{"path":%q,"side":%q,"line":%d,"claim":"This line breaks the caller.",`+
		`"quote":%q,"confidence":"high","severity":%q,"rigor":"walked"}`, path, side, line, "x", severity)
}

// want is what the store holds of the row in the end: the statuses of its
// findings, the first one first.
func (r ruleRow) want() []string {
	i := slices.IndexFunc(changes, func(c struct {
		name, body string
		survives   []string
		line       int
	},
	) bool {
		return c.name == r.change
	})
	status := "open"
	if slices.Contains(changes[i].survives, deciders[r.who]) {
		status = r.who
	}
	// A decision covers the severity it was made for, and anything lower.
	if r.next == "higher" {
		status = "open"
	}
	if r.next == "elsewhere" && changes[i].line != 0 {
		return []string{status, "open"}
	}
	return []string{status}
}

func TestWhoClosesAFindingAndForWhichCode(t *testing.T) {
	t.Chdir(t.TempDir())
	rows := ruleRows()
	each := func(visit func(r ruleRow)) {
		for _, r := range rows {
			visit(r)
		}
	}
	ruleGit(t, "init", "-q", "-b", "main")
	each(func(r ruleRow) { testkit.WriteFile(t, r.path(), "one\n") })
	ruleGit(t, "add", "-A")
	ruleGit(t, "commit", "-qm", "base")

	each(func(r ruleRow) { testkit.WriteFile(t, r.path(), ruleBody) })
	var first []string
	each(func(r ruleRow) { first = append(first, r.finding(4, "important")) })
	reviewRule(t, first, nil)
	sigs := map[string]string{}
	for _, entry := range storeEntries(t, ruleSlug) {
		sigs[fmt.Sprint(entry["path"])] = entrySig(t, entry)
	}
	each(func(r ruleRow) { r.decide(t, sigs[r.path()]) })

	var second, claims []string
	each(func(r ruleRow) {
		second = append(second, r.change2(t)...)
		if r.who == "agent" {
			claims = append(claims, fmt.Sprintf(`{"sig":%q,"status":"wont-fix","rationale":"The caller never passes this value, so it is fine."}`, sigs[r.path()]))
		}
	})
	reviewRule(t, second, claims)
	checkRule(t, rows)
}

func (r ruleRow) decide(t *testing.T, sig string) {
	t.Helper()
	if r.who != "agent" && r.who != "nobody" {
		decideRule(t, ruleRead(&testkit.Collector{}), sig, r.who)
	}
}

func decideRule(t *testing.T, read core.ReadRequest, sig, status string) {
	t.Helper()
	_, ref := triagecore.Run(t.Context(), &triagecore.Request{
		ReadRequest: read, Sig: sig, Status: status, Rationale: "Decided by a person who looked at the code.",
	})
	if ref != nil {
		t.Fatalf("triage %s: %v", sig, ref)
	}
}

// change2 changes the row's file and gives what the second review says of it.
func (r ruleRow) change2(t *testing.T) []string {
	t.Helper()
	for _, change := range changes {
		if change.name != r.change {
			continue
		}
		testkit.WriteFile(t, r.path(), change.body)
		line := max(change.line, 4)
		switch r.next {
		case "again":
			return []string{r.finding(line, "important")}
		case "lower":
			return []string{r.finding(line, "informational")}
		case "higher":
			return []string{r.finding(line, "critical")}
		case "elsewhere":
			return []string{r.finding(1, "important")}
		}
	}
	return nil
}

func checkRule(t *testing.T, rows []ruleRow) {
	t.Helper()
	got, severities := storedRule(t)
	for _, r := range rows {
		if want := r.want(); !slices.Equal(got[r.path()], want) {
			t.Errorf("%s decided, code %s, next review %s: findings %v, want %v", r.who, r.change, r.next, got[r.path()], want)
		}
		highest := "important"
		if r.next == "higher" {
			highest = "critical"
		}
		if severities[r.path()] != highest {
			t.Errorf("%s decided, code %s, next review %s: severity %s, want %s", r.who, r.change, r.next, severities[r.path()], highest)
		}
	}
}

// storedRule is each file's statuses, and the severity of its first finding.
func storedRule(t *testing.T) (statuses map[string][]string, severities map[string]string) {
	t.Helper()
	statuses, severities = map[string][]string{}, map[string]string{}
	names := map[string]bool{}
	for _, entry := range storeEntries(t, ruleSlug) {
		path, sig := fmt.Sprint(entry["path"]), entrySig(t, entry)
		if len(statuses[path]) == 0 {
			severities[path] = fmt.Sprint(entry["severity"])
		}
		statuses[path] = append(statuses[path], fmt.Sprint(entry["status"]))
		if names[sig] {
			t.Errorf("%s: two findings are named %s", path, sig)
		}
		names[sig] = true
	}
	return statuses, severities
}

func ruleGit(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func ruleRead(c *testkit.Collector) core.ReadRequest {
	runtime := testRuntime(c)
	runtime.Commander = coreexec.Runner{}
	return core.ReadRequest{Runtime: runtime, Repo: "acme/app", Pr: ruleSlug}
}

// reviewRule fetches the working tree and records a review that says findings.
func reviewRule(t *testing.T, findings, claims []string) {
	t.Helper()
	fetchRule(t, "")
	recordRule(t, findings, claims)
}

// fetchRule makes a bundle of the uncommitted work, or of the commits on base.
func fetchRule(t *testing.T, base string) {
	t.Helper()
	read := ruleRead(&testkit.Collector{})
	read.Pr = strings.TrimPrefix(ruleSlug, "local-")
	var human, diag bytes.Buffer
	if _, err := fetchcore.RunLocal(t.Context(), &fetchcore.LocalRequest{
		ReadRequest: read, Flags: fetchcore.LocalFlags{BaseRef: base}, Effective: core.Defaults(), Human: &human, Diag: &diag,
	}); err != nil {
		t.Fatalf("fetch-local: %v\n%s", err, diag.String())
	}
}

func recordRule(t *testing.T, findings, claims []string) {
	t.Helper()
	recordRead(t, ruleRead(&testkit.Collector{}), findings, claims)
}

func recordRead(t *testing.T, read core.ReadRequest, findings, claims []string) {
	t.Helper()
	review := map[string]json.RawMessage{
		"schema_version": json.RawMessage(`"1"`),
		"summary":        json.RawMessage(`"Read all of it."`),
		"findings":       json.RawMessage("[" + strings.Join(findings, ",") + "]"),
		"triage":         json.RawMessage("[" + strings.Join(claims, ",") + "]"),
	}
	raw, err := json.Marshal(review)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".verdict/state/"+read.Pr+"/review.json", raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ref := recordcore.Run(t.Context(), &recordcore.Request{ReadRequest: read, Effective: core.Defaults()}); ref != nil {
		t.Fatalf("record: %v (%s)", ref, ref.Message)
	}
}
