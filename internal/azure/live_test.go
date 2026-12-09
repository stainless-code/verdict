package azure

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	testHead   = "1111111111111111111111111111111111111111"
	testOther  = "2222222222222222222222222222222222222222"
	testProj   = "8d5b0f1e-3a77-4c0e-9d3b-0a1b2c3d4e5f"
	testBuild  = policyBuild
	testReview = policyMinApprovals
)

func pullDoc(status, merge, head string) string {
	return fmt.Sprintf(`{"status":%q,"mergeStatus":%q,"isDraft":true,"description":"body",`+
		`"lastMergeSourceCommit":{"commitId":%q},"repository":{"project":{"id":%q}},"createdBy":{"id":"author-1"}}`,
		status, merge, head, testProj)
}

func TestDecodePullDocStates(t *testing.T) {
	t.Parallel()
	for status, want := range map[string]string{"active": StateOpen, "completed": StateMerged, "abandoned": StateClosed} {
		doc, ok := DecodePullDoc(pullDoc(status, "succeeded", testHead))
		if !ok || doc.State != want || !doc.Draft || doc.Head != testHead || doc.ProjectID != testProj || doc.AuthorID != "author-1" {
			t.Fatalf("%s: got %+v ok=%v", status, doc, ok)
		}
	}
}

func TestDecodePullDocRefusesUnknownState(t *testing.T) {
	t.Parallel()
	noDraft := `{"status":"active","mergeStatus":"succeeded","lastMergeSourceCommit":{"commitId":"` + testHead + `"}}`
	for _, raw := range []string{pullDoc("notSet", "succeeded", testHead), `{}`, `[]`, `not json`, noDraft} {
		if _, ok := DecodePullDoc(raw); ok {
			t.Fatalf("read %q", raw)
		}
	}
}

func TestMergeFolds(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"succeeded": MergeMergeable, "conflicts": MergeConflicting, "rejectedByPolicy": MergeBlocked,
		"queued": MergeUnknown, "notSet": MergeUnknown, "failure": MergeUnknown, "": MergeUnknown,
	}
	for status, merge := range want {
		doc, _ := DecodePullDoc(pullDoc("active", status, testHead))
		if doc.Merge != merge {
			t.Fatalf("%q folded to %q, want %q", status, doc.Merge, merge)
		}
	}
}

func iterations(rows ...string) string {
	return fmt.Sprintf(`{"count":%d,"value":[%s]}`, len(rows), strings.Join(rows, ","))
}

func iteration(id int, sha string) string {
	return fmt.Sprintf(`{"id":%d,"sourceRefCommit":{"commitId":%q}}`, id, sha)
}

func TestLatestIterationIsTheHighestID(t *testing.T) {
	t.Parallel()
	got, ok := DecodeLatestIteration(iterations(iteration(2, testHead), iteration(3, testOther), iteration(1, testHead)))
	if !ok || got.ID != 3 || got.Source != testOther {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
}

func TestLatestIterationRefusesShortAnswers(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]string{
		"empty":        `{"count":0,"value":[]}`,
		"no list":      `{}`,
		"count short":  `{"count":2,"value":[` + iteration(1, testHead) + `]}`,
		"no commit":    `{"value":[{"id":1,"sourceRefCommit":{}}]}`,
		"no id":        `{"value":[{"sourceRefCommit":{"commitId":"` + testHead + `"}}]}`,
		"not json":     `x`,
		"duplicate id": iterations(iteration(2, testHead), iteration(2, testOther)),
	} {
		if _, ok := DecodeLatestIteration(raw); ok {
			t.Fatalf("%s: read", name)
		}
	}
}

func TestTiedHeadNeedsTheIterationSource(t *testing.T) {
	t.Parallel()
	pull := PullDoc{Head: testHead}
	if got := TiedHead(&pull, Iteration{ID: 1, Source: testHead}); got != testHead {
		t.Fatalf("matching pair gave %q", got)
	}
	if got := TiedHead(&pull, Iteration{ID: 2, Source: testOther}); got != "" {
		t.Fatalf("moved iteration gave %q", got)
	}
	if got := TiedHead(&PullDoc{}, Iteration{ID: 1}); got != "" {
		t.Fatalf("empty pair gave %q", got)
	}
}

func status(id int, genre, name, state string, iteration int) string {
	it := ""
	if iteration > 0 {
		it = fmt.Sprintf(`,"iterationId":%d`, iteration)
	}
	return fmt.Sprintf(`{"id":%d,"state":%q,"context":{"genre":%q,"name":%q}%s}`, id, state, genre, name, it)
}

func TestDecodeStatuses(t *testing.T) {
	t.Parallel()
	got, ok := DecodeStatuses(`{"count":2,"value":[` + status(1, "ci", "unit", "succeeded", 3) + `,` + status(2, "", "lint", "failed", 0) + `]}`)
	if !ok || len(got) != 2 || got[0].Key() != "ci/unit" || got[0].Iteration != 3 || got[1].Key() != "lint" || got[1].Iteration != 0 {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
}

func TestDecodeStatusesRefusesShapeless(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]string{
		"no list":     `{}`,
		"count short": `{"count":3,"value":[` + status(1, "ci", "unit", "succeeded", 1) + `]}`,
		"no name":     `{"value":[{"id":1,"state":"succeeded","context":{"genre":"ci"}}]}`,
		"no state":    `{"value":[{"id":1,"context":{"name":"unit"}}]}`,
		"no id":       `{"value":[{"state":"succeeded","context":{"name":"unit"}}]}`,
		"zero id":     `{"value":[{"id":0,"state":"succeeded","context":{"name":"unit"}}]}`,
		"negative id": `{"value":[{"id":-4,"state":"succeeded","context":{"name":"unit"}}]}`,
	} {
		if _, ok := DecodeStatuses(raw); ok {
			t.Fatalf("%s: read", name)
		}
	}
}

func evalRow(typeID, state string, enabled, blocking, deleted bool) string {
	return fmt.Sprintf(`{"status":%q,"configuration":{"isEnabled":%t,"isBlocking":%t,"isDeleted":%t,`+
		`"type":{"id":%q,"displayName":"T"},"settings":{"displayName":"gate"}}}`, state, enabled, blocking, deleted, typeID)
}

func evals(t *testing.T, rows ...string) []Evaluation {
	t.Helper()
	got, ok := DecodeEvaluations(`{"count":` + strconv.Itoa(len(rows)) + `,"value":[` + strings.Join(rows, ",") + `]}`)
	if !ok {
		t.Fatal("evaluations unreadable")
	}
	return got
}

func TestDecodeEvaluationsReadsTheRow(t *testing.T) {
	t.Parallel()
	got := evals(t, evalRow(testBuild, "approved", true, true, false))
	want := Evaluation{Name: "gate", TypeID: testBuild, Status: "approved", Blocking: true, Enabled: true}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %+v", got)
	}
}

func TestDecodeEvaluationsRefusesCutOrShapelessAnswers(t *testing.T) {
	t.Parallel()
	full := make([]string, EvaluationsTop)
	for i := range full {
		full[i] = evalRow(testBuild, "approved", true, true, false)
	}
	row := evalRow(testBuild, "approved", true, true, false)
	for name, raw := range map[string]string{
		"one past the cap": `{"value":[` + strings.Join(slices.Concat(full, full[:1]), ",") + `]}`,
		"token":            `{"continuationToken":"abc","value":[` + row + `]}`,
		"count short":      `{"count":4,"value":[` + row + `]}`,
		"no list":          `{}`,
		"no config":        `{"value":[{"status":"approved"}]}`,
		"no enabled":       `{"value":[{"status":"approved","configuration":{"isBlocking":true,"isDeleted":false,"type":{"id":"x"}}}]}`,
		"no blocking":      `{"value":[{"status":"approved","configuration":{"isEnabled":true,"isDeleted":false,"type":{"id":"x"}}}]}`,
		"no deleted":       `{"value":[{"status":"approved","configuration":{"isEnabled":true,"isBlocking":true,"type":{"id":"x"}}}]}`,
		"no type":          `{"value":[{"status":"approved","configuration":{"isEnabled":true,"isBlocking":true,"isDeleted":false}}]}`,
		"no status":        `{"value":[{"configuration":{"isEnabled":true,"isBlocking":true,"isDeleted":false,"type":{"id":"x"}}}]}`,
		"not json":         `x`,
		"empty is nil":     `{"value":null}`,
		"non-null token":   `{"continuationToken":1,"value":[]}`,
	} {
		if _, ok := DecodeEvaluations(raw); ok {
			t.Fatalf("%s: read", name)
		}
	}
}

// TestDecodeEvaluationsAcceptsAWholeHundred: a complete answer of exactly the
// cap, with a matching count and no continuation token, is not a cut one.
func TestDecodeEvaluationsAcceptsAWholeHundred(t *testing.T) {
	t.Parallel()
	rows := make([]string, EvaluationsTop)
	for i := range rows {
		rows[i] = evalRow(testBuild, "approved", true, true, false)
	}
	if got, ok := DecodeEvaluations(`{"count":100,"value":[` + strings.Join(rows, ",") + `]}`); !ok || len(got) != EvaluationsTop {
		t.Fatalf("a whole hundred read %d rows, ok=%v", len(got), ok)
	}
}

func TestDecodeEvaluationsAcceptsNullToken(t *testing.T) {
	t.Parallel()
	for _, token := range []string{`null`, `""`} {
		if got, ok := DecodeEvaluations(`{"continuationToken":` + token + `,"value":[]}`); !ok || len(got) != 0 {
			t.Fatalf("token %s: got %+v ok=%v", token, got, ok)
		}
	}
}

func TestEvaluationsURLPinsTheVersionAndThePage(t *testing.T) {
	t.Parallel()
	target := Target{Org: "https://dev.azure.com/acme", Project: "My Proj", Repo: "r", PR: 7}
	got, ok := target.EvaluationsURL(testProj)
	want := "https://dev.azure.com/acme/My%20Proj/_apis/policy/evaluations?artifactId=" +
		"vstfs%3A%2F%2F%2FCodeReview%2FCodeReviewId%2F" + testProj + "%2F7&$top=101&api-version=7.1-preview.1"
	if !ok || got != want {
		t.Fatalf("got %q ok=%v, want %q", got, ok, want)
	}
	for _, bad := range []string{"", "not-a-guid", testProj + "/../x", testProj + "&x=1"} {
		if _, ok := target.EvaluationsURL(bad); ok {
			t.Fatalf("project id %q accepted", bad)
		}
	}
}

func checkNames(checks []Check) string {
	parts := make([]string, 0, len(checks))
	for _, c := range checks {
		parts = append(parts, c.Name+"="+c.State)
	}
	return strings.Join(parts, ",")
}

func ciInput(t *testing.T, merge string, statuses []CommitStatus, rows ...string) *CIInput {
	t.Helper()
	return &CIInput{
		Pull: PullDoc{Head: testHead, MergeStatus: merge}, Latest: Iteration{ID: 3, Source: testHead},
		Statuses: statuses, Evaluations: evals(t, rows...),
	}
}

func TestCIUnknownWhenTheHeadMoved(t *testing.T) {
	t.Parallel()
	in := ciInput(t, "succeeded", nil)
	in.Latest.Source = testOther
	if _, why := CI(in); why == "" {
		t.Fatal("a head that is not the newest iteration's source read as known")
	}
}

func TestCIUnknownWhileTheMergeIsComputed(t *testing.T) {
	t.Parallel()
	for _, merge := range []string{"queued", "notSet", ""} {
		if _, why := CI(ciInput(t, merge, nil)); why == "" {
			t.Fatalf("mergeStatus %q read as known", merge)
		}
	}
}

func TestCIPolicyRows(t *testing.T) {
	t.Parallel()
	checks, why := CI(ciInput(t, "succeeded", nil,
		evalRow(testReview, "rejected", true, true, false),
		evalRow("custom", "approved", true, true, false),
		evalRow("custom2", "rejected", true, true, false),
		evalRow("custom3", "broken", true, true, false),
		evalRow("custom4", "queued", true, true, false),
		evalRow("custom5", "running", true, true, false),
		evalRow("custom6", "notApplicable", true, true, false),
		evalRow("custom7", "weird", true, true, false),
		evalRow("custom8", "rejected", false, true, false),
		evalRow("custom9", "rejected", true, false, false),
		evalRow("custom10", "rejected", true, true, true),
	))
	want := "gate=pass,gate=fail,gate=fail,gate=pending,gate=pending,gate=pass,gate=unknown"
	if why != "" || checkNames(checks) != want {
		t.Fatalf("got %q (%q), want %q", checkNames(checks), why, want)
	}
}

func TestCIApprovedBuildNeedsAHeadTiedStatus(t *testing.T) {
	t.Parallel()
	build := evalRow(testBuild, "approved", true, true, false)
	untied, _ := CI(ciInput(t, "succeeded", nil, build))
	if len(untied) != 1 || untied[0].State != CheckUnknown {
		t.Fatalf("an approved build with no status read %+v", untied)
	}
	wrongIteration, _ := CI(ciInput(t, "succeeded", []CommitStatus{{Name: "x", State: "succeeded", Iteration: 2, ID: 1}}, build))
	if wrongIteration[0].State != CheckUnknown {
		t.Fatalf("a status for an older iteration tied the build: %+v", wrongIteration)
	}
	failedStatus, _ := CI(ciInput(t, "succeeded", []CommitStatus{{Name: "x", State: "failed", Iteration: 3, ID: 1}}, build))
	if failedStatus[0].State != CheckUnknown {
		t.Fatalf("a failing status tied the build: %+v", failedStatus)
	}
	tied, _ := CI(ciInput(t, "succeeded", []CommitStatus{{Name: "x", State: "succeeded", Iteration: 3, ID: 1}}, build))
	if tied[0].State != CheckPass {
		t.Fatalf("a head-tied status left the build unknown: %+v", tied)
	}
}

func TestCIRejectedBuildFailsWithoutATie(t *testing.T) {
	t.Parallel()
	checks, _ := CI(ciInput(t, "succeeded", nil, evalRow(testBuild, "rejected", true, true, false)))
	if len(checks) != 1 || checks[0].State != CheckFail {
		t.Fatalf("got %+v", checks)
	}
}

func TestCIStatusRules(t *testing.T) {
	t.Parallel()
	checks, _ := CI(ciInput(t, "succeeded", []CommitStatus{
		{Genre: "ci", Name: "a", State: "succeeded", Iteration: 3, ID: 1},
		{Genre: "ci", Name: "b", State: "succeeded", Iteration: 0, ID: 2},
		{Genre: "ci", Name: "c", State: "failed", Iteration: 0, ID: 3},
		{Genre: "ci", Name: "d", State: "error", Iteration: 3, ID: 4},
		{Genre: "ci", Name: "e", State: "pending", Iteration: 3, ID: 5},
		{Genre: "ci", Name: "f", State: "notSet", Iteration: 3, ID: 6},
		{Genre: "ci", Name: "g", State: "notApplicable", Iteration: 3, ID: 7},
		{Genre: "ci", Name: "h", State: "mystery", Iteration: 3, ID: 8},
		{Genre: "ci", Name: "old", State: "failed", Iteration: 2, ID: 9},
	}))
	want := "ci/a=pass,ci/b=unknown,ci/c=fail,ci/d=fail,ci/e=pending,ci/f=pending,ci/g=pass,ci/h=unknown"
	if checkNames(checks) != want {
		t.Fatalf("got %q, want %q", checkNames(checks), want)
	}
}

func TestCIKeepsTheNewestStatusPerName(t *testing.T) {
	t.Parallel()
	checks, _ := CI(ciInput(t, "succeeded", []CommitStatus{
		{Genre: "ci", Name: "a", State: "failed", Iteration: 3, ID: 1},
		{Genre: "ci", Name: "a", State: "succeeded", Iteration: 3, ID: 2},
		{Genre: "ci", Name: "b", State: "succeeded", Iteration: 3, ID: 3},
		{Genre: "ci", Name: "b", State: "failed", Iteration: 3, ID: 4},
	}))
	if checkNames(checks) != "ci/a=pass,ci/b=fail" {
		t.Fatalf("got %q", checkNames(checks))
	}
}

// TestCIKeepsDifferentPairsApart: two statuses that spell one display name
// are still two statuses, and a failure is never shadowed by the other's pass.
func TestCIKeepsDifferentPairsApart(t *testing.T) {
	t.Parallel()
	checks, _ := CI(ciInput(t, "succeeded", []CommitStatus{
		{Genre: "a", Name: "b/c", State: "succeeded", Iteration: 3, ID: 2},
		{Genre: "a/b", Name: "c", State: "failed", Iteration: 3, ID: 1},
	}))
	if checkNames(checks) != "a/b/c=pass,a/b/c=fail" {
		t.Fatalf("got %q", checkNames(checks))
	}
}

func TestCINoChecksIsAnEmptyKnownList(t *testing.T) {
	t.Parallel()
	checks, why := CI(ciInput(t, "succeeded", nil, evalRow(testReview, "approved", true, true, false)))
	if why != "" || len(checks) != 0 {
		t.Fatalf("got %+v %q", checks, why)
	}
}

func TestDecodeReviewers(t *testing.T) {
	t.Parallel()
	got, ok := DecodeReviewers(`{"count":2,"value":[{"id":"b","vote":-5},{"id":"a","vote":10}]}`)
	if !ok || len(got) != 2 || got[0] != (Reviewer{ID: "a", Vote: 10}) || got[1] != (Reviewer{ID: "b", Vote: -5}) {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
	if empty, ok := DecodeReviewers(`{"count":0,"value":[]}`); !ok || len(empty) != 0 {
		t.Fatalf("no reviewers is an answer: %+v ok=%v", empty, ok)
	}
}

func TestDecodeReviewersRefusesShapeless(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]string{
		"no list": `{}`, "no id": `{"value":[{"vote":1}]}`, "no vote": `{"value":[{"id":"a"}]}`,
		"count short": `{"count":2,"value":[{"id":"a","vote":0}]}`,
	} {
		if _, ok := DecodeReviewers(raw); ok {
			t.Fatalf("%s: read", name)
		}
	}
}

func TestThreadURLsTakeOnlyPositiveIDs(t *testing.T) {
	t.Parallel()
	target := Target{Org: "https://dev.azure.com/acme", Project: "p", Repo: "r", PR: 7}
	got, ok := target.ThreadURL("12")
	if !ok || got != "https://dev.azure.com/acme/p/_apis/git/repositories/r/pullRequests/7/threads/12?api-version=7.1" {
		t.Fatalf("got %q ok=%v", got, ok)
	}
	if got, ok := target.ThreadCommentsURL("12"); !ok || !strings.HasSuffix(got, "/threads/12/comments?api-version=7.1") {
		t.Fatalf("got %q ok=%v", got, ok)
	}
	for _, bad := range []string{"", "0", "-1", "01", "1/../2", "1?x", "a", " 1"} {
		refusesThread(t, target, bad)
	}
}

func refusesThread(t *testing.T, target Target, id string) {
	t.Helper()
	if _, ok := target.ThreadURL(id); ok {
		t.Fatalf("thread %q accepted", id)
	}
	if _, ok := target.ThreadCommentsURL(id); ok {
		t.Fatalf("thread comments %q accepted", id)
	}
}

func TestDiffURLTakesOnlyWholeCommits(t *testing.T) {
	t.Parallel()
	target := Target{Org: "https://dev.azure.com/acme", Project: "p", Repo: "r", PR: 7}
	got, ok := target.DiffURL(testHead, testOther)
	if !ok || !strings.Contains(got, "baseVersion="+testHead+"&baseVersionType=commit&targetVersion="+testOther) ||
		!strings.Contains(got, "$top=1000") {
		t.Fatalf("got %q ok=%v", got, ok)
	}
	for _, bad := range [][2]string{{"", testOther}, {testHead, "abc"}, {testHead, testOther + "&x"}, {"HEAD", testOther}} {
		if _, ok := target.DiffURL(bad[0], bad[1]); ok {
			t.Fatalf("compare %v accepted", bad)
		}
	}
}

func TestDecodeChangedFiles(t *testing.T) {
	t.Parallel()
	got, ok := DecodeChangedFiles(`{"allChangesIncluded":true,"changes":[{"item":{"path":"/a/b.go"}},{"item":{"path":"/c.go"}}]}`)
	if !ok || len(got) != 2 || got[0] != "a/b.go" || got[1] != "c.go" {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
	if none, ok := DecodeChangedFiles(`{"allChangesIncluded":true,"changes":[]}`); !ok || len(none) != 0 {
		t.Fatalf("no change is an answer: %+v ok=%v", none, ok)
	}
}

func TestDecodeChangedFilesRefusesACutAnswer(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]string{
		"not all":    `{"allChangesIncluded":false,"changes":[{"item":{"path":"/a"}}]}`,
		"no flag":    `{"changes":[{"item":{"path":"/a"}}]}`,
		"no list":    `{"allChangesIncluded":true}`,
		"empty path": `{"allChangesIncluded":true,"changes":[{"item":{}}]}`,
	} {
		if _, ok := DecodeChangedFiles(raw); ok {
			t.Fatalf("%s: read", name)
		}
	}
}

func TestLikers(t *testing.T) {
	t.Parallel()
	got, ok := Likers(map[string]any{"usersLiked": []any{map[string]any{"id": "a"}, map[string]any{"id": "b"}}})
	if !ok || len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
	if none, ok := Likers(map[string]any{}); !ok || len(none) != 0 {
		t.Fatalf("no likes is an answer: %+v ok=%v", none, ok)
	}
}

func TestLikersRefusesAnEntryWithNoID(t *testing.T) {
	t.Parallel()
	for name, comment := range map[string]map[string]any{
		"no id":    {"usersLiked": []any{map[string]any{"displayName": "x"}}},
		"not obj":  {"usersLiked": []any{"x"}},
		"not list": {"usersLiked": "x"},
	} {
		if _, ok := Likers(comment); ok {
			t.Fatalf("%s: read", name)
		}
	}
}

func TestDecodeThreadsRefusesACountThatDisagrees(t *testing.T) {
	t.Parallel()
	if _, ok := DecodeThreads(`{"count":3,"value":[{"id":1}]}`); ok {
		t.Fatal("a list shorter than its count was read")
	}
	if got, ok := DecodeThreads(`{"count":1,"value":[{"id":1}]}`); !ok || len(got) != 1 {
		t.Fatalf("a whole list was refused: %+v ok=%v", got, ok)
	}
}
