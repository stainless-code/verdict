package panelcore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	executionSig    = "1fd35ceaaa1fc0a98e1486617b35249c646ee577"
	executionReview = `{"schema_version":"2","execution":{"id":"execution-A","finders":2},"findings":[{"path":"notes.txt","line":1,"side":"RIGHT","severity":"important","claim":"Unhandled await error path here.","quote":"return unsafeValue","confidence":"high"}]}`
	executionDiff   = "diff --git a/notes.txt b/notes.txt\n--- a/notes.txt\n+++ b/notes.txt\n@@ -1 +1 @@\n-return safeValue\n+return unsafeValue\n"
)

func writeExecutionFile(t *testing.T, dir, name string, raw []byte) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func testDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func executionFixture(t *testing.T, verdict, checker, quote string, missing bool) string {
	t.Helper()
	dir := t.TempDir()
	writeExecutionFile(t, dir, "run.json", []byte(`{"execution":{"id":"execution-A","finders":2}}`))
	writeExecutionFile(t, dir, "PR.json", []byte(`{"headRefOid":"head"}`))
	writeExecutionFile(t, dir, "review.json", []byte(executionReview))
	writeExecutionFile(t, dir, "full.diff", []byte(executionDiff))
	plan := []byte(`{"checks":[{"sig":"1fd35ceaaa1fc0a98e1486617b35249c646ee577","origin":"finder-1","checker":"finder-2"}]}`)
	plan = []byte(strings.ReplaceAll(string(plan), `"checker":"finder-2"`, `"checker":"`+checker+`"`))
	writeExecutionFile(t, dir, filepath.Join("verification", "plan.json"), plan)
	bindings := map[string]any{
		"schema_version": "2", "execution_id": "execution-A", "status": "complete", "head_sha": "head",
		"diff_sha256": testDigest([]byte(executionDiff)), "review_sha256": testDigest([]byte(executionReview)), "plan_sha256": testDigest(plan),
	}
	data, err := json.Marshal(bindings)
	if err != nil {
		t.Fatal(err)
	}
	writeExecutionFile(t, dir, "launcher.json", data)
	delete(bindings, "status")
	results := []any{}
	if !missing {
		results = append(results, map[string]any{
			"sig": executionSig, "checker": checker, "verdict": verdict, "evidence": "The selected branch changes the return value.",
			"quote": map[string]any{"path": "notes.txt", "side": "RIGHT", "line": 1, "text": quote},
		})
	}
	bindings["results"] = results
	data, err = json.Marshal(bindings)
	if err != nil {
		t.Fatal(err)
	}
	writeExecutionFile(t, dir, filepath.Join("verification", "verdicts.json"), data)
	return dir
}

func executionEntry() *jq.Obj {
	return jq.NewObj("sig", executionSig, "status", "open", "severity", "important", "verification", jq.NewObj("quote", "verified"))
}

func TestExecutionConfirmsGroundedOtherFinder(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	state := CheckExecution(dir, nil)
	entry := executionEntry()
	state.Stamp([]any{entry})
	cross := readCross(entry)
	if !state.Active || readcommon.FieldOf(cross, "status") != "confirmed" || state.Problem() != "" || !EligibleCross(cross) {
		t.Fatalf("grounded confirmation rejected: %+v, %v", state, cross)
	}
}

func readCross(entry *jq.Obj) any {
	value, _ := entry.Get("verification")
	return readcommon.FieldOf(value, "cross")
}

func TestExecutionRejectsForgedConfirmation(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return imaginaryValue", false)
	assertExecutionIneligible(t, dir)
}

func TestExecutionRejectsSelfCheck(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-1", "return unsafeValue", false)
	assertExecutionIneligible(t, dir)
}

func TestExecutionKeepsVerifiedRefutationIneligible(t *testing.T) {
	dir := executionFixture(t, "refuted", "finder-2", "return unsafeValue", false)
	assertExecutionIneligible(t, dir)
}

func TestExecutionMissingRowsAreInsufficient(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", true)
	assertExecutionIneligible(t, dir)
}

func TestExecutionRejectsStaleDigest(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	writeExecutionFile(t, dir, "full.diff", []byte(executionDiff+"\n"))
	assertExecutionIneligible(t, dir)
}

func TestExecutionRejectsStrippedManifest(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	if err := os.Remove(filepath.Join(dir, "launcher.json")); err != nil {
		t.Fatal(err)
	}
	assertExecutionIneligible(t, dir)
}

func TestExecutionCannotStripReviewReference(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	writeExecutionFile(t, dir, "review.json", []byte(`{"schema_version":"1","findings":[]}`))
	assertExecutionIneligible(t, dir)
}

func assertExecutionIneligible(t *testing.T, dir string) {
	t.Helper()
	state := CheckExecution(dir, nil)
	entry := executionEntry()
	state.Stamp([]any{entry})
	receipt := &core.EvidenceReceipt{}
	state.ApplyEvidence(receipt)
	if EligibleCross(readCross(entry)) {
		t.Fatal("unsafe execution admitted to eligibility")
	}
	if !receipt.Insufficient {
		t.Fatalf("unsafe execution reported sufficient: %+v", state)
	}
}

func TestExecutionRetainsPriorRefutation(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	state := CheckExecution(dir, nil)
	entry := executionEntry()
	verification, _ := entry.Get("verification")
	prior, ok := verification.(*jq.Obj)
	if !ok {
		t.Fatal("fixture verification is not an object")
	}
	prior.Set("panel", []any{jq.NewObj("model", "finder-2", "verdict", "refuted", "evidence", "The earlier check found a live dispute.")})
	state.Stamp([]any{entry})
	if status := readcommon.FieldOf(readCross(entry), "status"); status != "contested" {
		t.Fatalf("prior refutation left status %v, want contested", status)
	}
	if EligibleCross(readCross(entry)) {
		t.Fatal("current confirmation erased a prior refutation")
	}
	receipt := &core.EvidenceReceipt{}
	state.ApplyEvidence(receipt)
	if !receipt.Insufficient {
		t.Fatal("prior refutation became sufficient")
	}
}

func TestCheckerQuoteRejectsUnknownField(t *testing.T) {
	_, err := parseQuote(map[string]any{"path": "notes.txt", "side": "RIGHT", "line": 1, "text": "return unsafeValue", "lien": 1})
	if err == nil {
		t.Fatal("checker quote accepted unknown field lien")
	}
}

func TestExecutionRejectsReceiptWithoutReferences(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	if err := os.Remove(filepath.Join(dir, "launcher.json")); err != nil {
		t.Fatal(err)
	}
	writeExecutionFile(t, dir, "run.json", []byte(`{"schema_version":"1"}`))
	writeExecutionFile(t, dir, "review.json", []byte(`{"schema_version":"1","findings":[]}`))
	assertExecutionIneligible(t, dir)
}

func TestExecutionIgnoresAddressedHistory(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	state := CheckExecution(dir, nil)
	state.Stamp([]any{executionEntry(), jq.NewObj("sig", "old", "status", "addressed", "severity", "important")})
	if gap := state.Problem(); gap != "" {
		t.Fatalf("addressed history blocks execution: %s", gap)
	}
}

func TestFailedResultsPublishNoSpecGap(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	review := strings.TrimSuffix(executionReview, "}") + `,"spec_checks":[{"item":"item-1","status":"violated","finding_sig":"1fd35ceaaa1fc0a98e1486617b35249c646ee577"}]}`
	writeExecutionFile(t, dir, "review.json", []byte(review))
	manifest, _ := readObject(dir, "launcher.json")
	manifest.Set("review_sha256", testDigest([]byte(review)))
	writeExecutionFile(t, dir, "launcher.json", []byte(manifest.MarshalCompact()))
	path := filepath.Join("verification", "verdicts.json")
	receipt, _ := readObject(dir, path)
	receipt.Set("review_sha256", testDigest([]byte(review)))
	rows, _ := receipt.Get("results")
	receipt.Set("results", append(jq.Elements(rows), jq.NewObj("sig", executionSig, "checker", "finder-1",
		"verdict", "insufficient", "evidence", "Unassigned extra result.")))
	writeExecutionFile(t, dir, path, []byte(receipt.MarshalCompact()))
	state := CheckExecution(dir, nil)
	if state.Problem() != "execution: execution received an unexpected checker or duplicate" || state.SpecGap != "" {
		t.Fatalf("problem = %q, spec gap = %q", state.Problem(), state.SpecGap)
	}
}

// An unfinished review has one thing to say: finish it.
func TestAnUnfinishedExecutionNamesNoPoint(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	review := strings.TrimSuffix(executionReview, "}") + `,"spec_checks":[{"item":"item-1","status":"violated"}]}`
	writeExecutionFile(t, dir, "review.json", []byte(review))
	for _, name := range []string{"launcher.json", filepath.Join("verification", "verdicts.json")} {
		doc, _ := readObject(dir, name)
		doc.Set("review_sha256", testDigest([]byte(review)))
		if name == "launcher.json" {
			doc.Set("status", "partial")
		}
		writeExecutionFile(t, dir, name, []byte(doc.MarshalCompact()))
	}
	state := CheckExecution(dir, nil)
	if got := state.EvidenceProblem().Message; got != "execution manifest is incomplete" || state.SpecGap != "" {
		t.Fatalf("message = %q, spec gap = %q", got, state.SpecGap)
	}
}

func TestExecutionReadsDiffAboveReceiptLimit(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	diff := []byte(executionDiff + strings.Repeat(" ", 33554432) + "\n")
	writeExecutionFile(t, dir, "full.diff", diff)
	for _, path := range []string{"launcher.json", filepath.Join("verification", "verdicts.json")} {
		doc, _ := readObject(dir, path)
		doc.Set("diff_sha256", testDigest(diff))
		writeExecutionFile(t, dir, path, []byte(doc.MarshalCompact()))
	}
	if state := CheckExecution(dir, nil); !state.Active || state.Problem() != "" {
		t.Fatalf("large captured diff: %q", state.Problem())
	}
}

func TestExecutionCannotStampOnRefreshedHead(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	state := CheckExecution(dir, nil)
	writeExecutionFile(t, dir, "PR.json", []byte(`{"headRefOid":"next-head"}`))
	entry := executionEntry()
	state.Stamp([]any{entry})
	if EligibleCross(readCross(entry)) || state.Problem() != "execution: bundle head changed before applying cross checks" {
		t.Fatalf("refresh left cross = %v, problem = %q", readCross(entry), state.Problem())
	}
}

func TestExecutionRestoresStrippedCrossFromBoundArtifacts(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	entry := executionEntry()
	state := CheckExecution(dir, nil)
	state.Stamp([]any{entry})
	if readCross(entry) == nil || !EligibleCross(readCross(entry)) || state.Problem() != "" {
		t.Fatalf("bound confirmation was not restored: %v; %s", readCross(entry), state.Problem())
	}
}

func TestExecutionStrippedCrossWithoutReceiptIsInsufficient(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	if err := os.Remove(filepath.Join(dir, "verification", "verdicts.json")); err != nil {
		t.Fatal(err)
	}
	assertExecutionIneligible(t, dir)
}

func TestExecutionStrippedCrossWithoutExpectedRowIsInsufficient(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", true)
	assertExecutionIneligible(t, dir)
}

func TestExecutionIgnoresForgedStoredCross(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", true)
	entry := executionEntry()
	verification, _ := entry.Get("verification")
	stamp, ok := verification.(*jq.Obj)
	if !ok {
		t.Fatal("fixture verification is not an object")
	}
	stamp.Set("cross", jq.NewObj("execution_id", "execution-A", "status", "confirmed", "expected", []any{"finder-2"}, "checks", []any{jq.NewObj("checker", "finder-2", "verdict", "confirmed", "quote_status", "verified")}))
	state := CheckExecution(dir, nil)
	state.Stamp([]any{entry})
	receipt := &core.EvidenceReceipt{}
	state.ApplyEvidence(receipt)
	if EligibleCross(readCross(entry)) || !receipt.Insufficient {
		t.Fatalf("forged stamp survived: %v; %+v", readCross(entry), receipt)
	}
}

func TestExecutionPartialRetainsChecksWithoutEligibility(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	manifest, _ := readObject(dir, "launcher.json")
	manifest.Set("status", "partial")
	writeExecutionFile(t, dir, "launcher.json", []byte(manifest.MarshalCompact()))
	state := CheckExecution(dir, nil)
	entry := executionEntry()
	state.Stamp([]any{entry})
	cross := readCross(entry)
	if EligibleCross(cross) || readcommon.FieldOf(cross, "status") != "pending" {
		t.Fatalf("partial execution was eligible: %v", cross)
	}
	checks := jq.Elements(readcommon.FieldOf(cross, "checks"))
	if len(checks) != 1 || readcommon.FieldOf(checks[0], "checker") != "finder-2" || readcommon.FieldOf(checks[0], "verdict") != "confirmed" {
		t.Fatalf("partial check details lost: %v", checks)
	}
	if state.Problem() != "execution: execution manifest is incomplete" {
		t.Fatalf("partial problem = %q", state.Problem())
	}
}

func TestExecutionCannotStampAfterRetirement(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	state := CheckExecution(dir, nil)
	writeExecutionFile(t, dir, "run.json", []byte(`{"schema_version":"1","finders":1,"superseded":"retired-execution"}`))
	entry := executionEntry()
	state.Stamp([]any{entry})
	if EligibleCross(readCross(entry)) || state.Problem() != "execution: captured execution changed before applying cross checks" {
		t.Fatalf("retired execution stamped: cross=%v problem=%s", readCross(entry), state.Problem())
	}
}

func TestExecutionCapturedTopologyCannotBecomeManual(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	writeExecutionFile(t, dir, "run.json", []byte(`{"schema_version":"1","finders":2}`))
	writeExecutionFile(t, dir, "review.json", []byte(`{"schema_version":"1","findings":[],"summary":"No findings."}`))
	for _, path := range []string{"launcher.json", filepath.Join("verification", "verdicts.json")} {
		if err := os.Remove(filepath.Join(dir, path)); err != nil {
			t.Fatal(err)
		}
	}
	state := CheckExecution(dir, nil)
	entry := executionEntry()
	state.Stamp([]any{entry})
	receipt := &core.EvidenceReceipt{}
	state.ApplyEvidence(receipt)
	if !state.Active || !receipt.Insufficient || EligibleCross(readCross(entry)) {
		t.Fatalf("captured topology became manual: state=%+v receipt=%+v cross=%v", state, receipt, readCross(entry))
	}
}

func TestStampRefusesAReceiptChangedAfterCheck(t *testing.T) {
	cases := []struct {
		tamper func(t *testing.T, dir string)
		name   string
	}{
		{name: "removed", tamper: func(t *testing.T, dir string) {
			t.Helper()
			if err := os.Remove(filepath.Join(dir, "verification", "verdicts.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "replaced", tamper: func(t *testing.T, dir string) {
			t.Helper()
			path := filepath.Join(dir, "verification", "verdicts.json")
			if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertReceiptChangeRefused(t, tc.tamper)
		})
	}
}

func assertReceiptChangeRefused(t *testing.T, tamper func(t *testing.T, dir string)) {
	t.Helper()
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	state := CheckExecution(dir, nil)
	if state.Problem() != "" {
		t.Fatalf("fixture problem = %q", state.Problem())
	}
	tamper(t, dir)
	entry := executionEntry()
	state.Stamp([]any{entry})
	if cross := readCross(entry); readcommon.FieldOf(cross, "status") == "confirmed" {
		t.Fatalf("stamped confirmed cross after the receipt changed: %v", cross)
	}
	if state.Problem() != "execution: execution panel receipt changed before applying cross checks" {
		t.Fatalf("problem = %q", state.Problem())
	}
}

func writeStoredFinders(t *testing.T, dir, name string, completed int) {
	t.Helper()
	writeStoredSummary(t, dir, name, "head", completed)
}

func writeStoredSummary(t *testing.T, dir, name, head string, completed int) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"head": head,
		"verification": map[string]any{"finders": map[string]any{
			"completed": completed, "confirmed": 0, "contested": 0, "pending": 1,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeExecutionFile(t, dir, name, raw)
}

func withStoredCross(t *testing.T) *jq.Obj {
	t.Helper()
	entry := executionEntry()
	verification, _ := entry.Get("verification")
	stamp, ok := verification.(*jq.Obj)
	if !ok {
		t.Fatal("fixture verification is not an object")
	}
	stamp.Set("cross", jq.NewObj("execution_id", "execution-A", "status", "confirmed",
		"expected", []any{"finder-2"}, "checks", []any{jq.NewObj("checker", "finder-2", "verdict", "confirmed", "quote_status", "verified")}))
	return entry
}

// A receipt of uncommitted work carries no commit, only the diff it covers.
func TestExecutionReceiptOfUncommittedWorkKeepsCapture(t *testing.T) {
	const diff = "a diff of uncommitted work\n"
	sum := sha256.Sum256([]byte(diff))
	reviewed := hex.EncodeToString(sum[:])
	dir := filepath.Join(t.TempDir(), "local-work")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeExecutionFile(t, dir, "full.diff", []byte(diff))
	writeExecutionFile(t, dir, "source.json", []byte(`{"kind":"worktree","dirty":true,"head_sha":null,"diff_sha256":"`+reviewed+`"}`))
	for recorded, required := range map[string]bool{reviewed: true, strings.Repeat("0", 64): false} {
		writeExecutionFile(t, dir, "record.json", []byte(`{"head":"dirty","diff_sha256":"`+recorded+`","verification":{"finders":{"completed":2}}}`))
		if state := CheckExecution(dir, nil); state.CrossRequired != required {
			t.Errorf("record of %s: CrossRequired = %v, want %v", recorded, state.CrossRequired, required)
		}
	}
}

func requirePendingCross(t *testing.T, dir string) {
	t.Helper()
	state := CheckExecution(dir, nil)
	if !state.CrossRequired {
		t.Fatalf("CrossRequired = false; want the two-finder capture kept (state=%+v)", state)
	}
	entry := withStoredCross(t)
	state.Stamp([]any{entry})
	if cross := readCross(entry); readcommon.FieldOf(cross, "status") != "pending" || EligibleCross(cross) {
		t.Fatalf("cross = %v; want a two-finder pending, ineligible capture", cross)
	}
}

func requireManualCapture(t *testing.T, dir string) {
	t.Helper()
	state := CheckExecution(dir, nil)
	if state.Active || state.CrossRequired || state.Gap != "" {
		t.Fatalf("state = %+v, want a manual capture", state)
	}
	entry := withStoredCross(t)
	state.Stamp([]any{entry})
	if cross := readCross(entry); cross != nil {
		t.Fatalf("manual capture kept cross = %v", cross)
	}
}

func retireBoundArtifacts(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{"launcher.json", filepath.Join("verification", "verdicts.json"), filepath.Join("verification", "plan.json")} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	writeExecutionFile(t, dir, "run.json", []byte(`{"schema_version":"1"}`))
	writeExecutionFile(t, dir, "review.json", []byte(`{"schema_version":"1","findings":[]}`))
}

func TestExecutionReceiptKeepsCaptureWithoutArtifacts(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	retireBoundArtifacts(t, dir)
	writeStoredFinders(t, dir, "record.json", 2)
	state := CheckExecution(dir, nil)
	if state.Active || !state.CrossRequired {
		t.Fatalf("state = %+v, want a captured execution with no live artifacts", state)
	}
	entry := executionEntry()
	state.Stamp([]any{entry})
	cross := readCross(entry)
	if readcommon.FieldOf(cross, "status") != "pending" || EligibleCross(cross) {
		t.Fatalf("stripped cross with no bound artifact = %v, want pending and ineligible", cross)
	}
	receipt := &core.EvidenceReceipt{}
	state.ApplyEvidence(receipt)
	if !receipt.Insufficient {
		t.Fatalf("receipt = %+v, want insufficient", receipt)
	}
	if problem := state.Problem(); problem != "execution: captured execution artifacts missing" {
		t.Fatalf("problem = %q", problem)
	}
}

func TestExecutionPartialTwoFinderReceiptKeepsCapture(t *testing.T) {
	for _, name := range []string{"record.json", "post.json"} {
		t.Run(name, func(t *testing.T) {
			dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
			retireBoundArtifacts(t, dir)
			writeStoredFinders(t, dir, name, 1)
			requirePendingCross(t, dir)
		})
	}
}

func TestExecutionIgnoresReceiptForAnotherHead(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	retireBoundArtifacts(t, dir)
	writeStoredSummary(t, dir, "post.json", "earlier-head", 2)
	writeStoredSummary(t, dir, "record.json", "earlier-head", 2)
	requireManualCapture(t, dir)
}

func TestExecutionStaleReviewReferenceKeepsOneFinderPolicyManual(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	retireBoundArtifacts(t, dir)
	writeExecutionFile(t, dir, "run.json", []byte(`{"schema_version":"1","finders":0,"resolved":{"defaults":{"values":{"finders":1}}}}`))
	writeExecutionFile(t, dir, "review.json", []byte(`{"schema_version":"1","findings":[],"execution":{"id":"stale-execution","finders":2}}`))

	state := CheckExecution(dir, nil)
	if state.CrossRequired || state.Gap != "" {
		t.Fatalf("state = %+v; want the explicit one-finder policy to ignore a stale review reference", state)
	}
}

func TestExecutionFailsClosedOnOutOfRangeFinderCount(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	retireBoundArtifacts(t, dir)
	writeExecutionFile(t, dir, "run.json", []byte(`{"schema_version":"1","finders":3}`))
	requirePendingCross(t, dir)
}

func TestExecutionStaleReceiptKeepsOneFinderPolicyManual(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	retireBoundArtifacts(t, dir)
	writeExecutionFile(t, dir, "run.json", []byte(`{"schema_version":"1","finders":0,"resolved":{"defaults":{"values":{"finders":1}}}}`))
	writeExecutionFile(t, dir, filepath.Join(executionVerification, "verdicts.json"), []byte(`{"execution_id":"stale-execution"}`))

	state := CheckExecution(dir, nil)
	if state.CrossRequired {
		t.Fatalf("CrossRequired = true; want an explicit one-finder policy to stay manual over a stale receipt (state=%+v)", state)
	}
}

const oneFinderDefault = `{"schema_version":"1","finders":0,"resolved":{"defaults":{"values":{"finders":1}}}}`

func TestExecutionCurrentHeadReceiptOutranksConfigDefault(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	retireBoundArtifacts(t, dir)
	writeExecutionFile(t, dir, "run.json", []byte(oneFinderDefault))
	writeStoredFinders(t, dir, "record.json", 2)
	requirePendingCross(t, dir)
}

func TestExecutionHonorsCapturedOneFinderDefault(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	retireBoundArtifacts(t, dir)
	writeExecutionFile(t, dir, "run.json", []byte(oneFinderDefault))
	writeStoredSummary(t, dir, "post.json", "earlier-head", 2)
	requireManualCapture(t, dir)
}

func TestExecutionExplicitOneFinderOutranksReceipt(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	retireBoundArtifacts(t, dir)
	writeExecutionFile(t, dir, "run.json", []byte(`{"schema_version":"1","finders":1}`))
	writeStoredFinders(t, dir, "record.json", 2)
	requireManualCapture(t, dir)
}

func TestExecutionExplicitOneFinderDiscardsStaleReferences(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	retireBoundArtifacts(t, dir)
	writeExecutionFile(t, dir, "run.json", []byte(`{"schema_version":"1","finders":1}`))
	writeExecutionFile(t, dir, "review.json", []byte(`{"schema_version":"1","findings":[],"execution":{"id":"stale-execution","finders":2}}`))
	writeExecutionFile(t, dir, filepath.Join(executionVerification, "verdicts.json"), []byte(`{"execution_id":"stale-execution"}`))
	requireManualCapture(t, dir)
}

func TestExecutionManualCaptureClearsStoredCross(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	retireBoundArtifacts(t, dir)
	writeExecutionFile(t, dir, "run.json", []byte(`{"schema_version":"1","finders":1}`))
	entry := executionEntry()
	verification, _ := entry.Get("verification")
	stamp, ok := verification.(*jq.Obj)
	if !ok {
		t.Fatal("fixture verification is not an object")
	}
	stamp.Set("cross", jq.NewObj("execution_id", "execution-A", "status", "confirmed",
		"expected", []any{"finder-2"}, "checks", []any{jq.NewObj("checker", "finder-2", "verdict", "confirmed", "quote_status", "verified")}))
	state := CheckExecution(dir, nil)
	if state.Active || state.CrossRequired {
		t.Fatalf("state = %+v, want a manual capture", state)
	}
	state.Stamp([]any{entry})
	if cross := readCross(entry); cross != nil {
		t.Fatalf("manual capture kept cross = %v", cross)
	}
}

// A finding of an earlier round has no checker in this one, so stamping it
// could only turn a confirmation into a check nobody will ever finish.
func TestStampLeavesACarriedFindingItsStanding(t *testing.T) {
	dir := executionFixture(t, "confirmed", "finder-2", "return unsafeValue", false)
	carried := withStoredCross(t)
	carried.Set("sig", "a finding of an earlier round")
	reported := executionEntry()
	state := CheckExecution(dir, nil)
	state.Stamp([]any{carried, reported})
	if cross := readCross(carried); readcommon.FieldOf(cross, "status") != "confirmed" || !EligibleCross(cross) {
		t.Errorf("carried cross = %v, want its earlier confirmation", cross)
	}
	if !state.Carried(carried) || state.Carried(reported) {
		t.Errorf("Carried = %v and %v, want the earlier round's alone", state.Carried(carried), state.Carried(reported))
	}
	if state.BlockingGap != "" {
		t.Errorf("the carried finding is this run's gap: %q", state.BlockingGap)
	}
}

// The cross checks are read from today's findings, so the part of a stored
// receipt that they caused goes with them, and nothing else does.
func TestApplyEvidenceClearsOnlyTheExecutionsPart(t *testing.T) {
	t.Parallel()
	const (
		gap    = "blocking cross check missing, unverified or contested"
		stored = ExecutionEvidencePrefix + gap
	)
	settled := Execution{Active: true, CrossRequired: true, reviewSHA: "this review"}
	asIs := func(*Execution) {}
	for _, tc := range []struct {
		change  func(*Execution)
		name    string
		only    string
		gaps    []string
		cleared bool
	}{
		{name: "its own execution settled", change: asIs, only: "this review", gaps: []string{stored, "a warning"}, cleared: true},
		{name: "another gap beside it", change: asIs, gaps: []string{stored, "a quote does not match"}},
		{name: "still open", only: "this review", gaps: []string{stored}, change: func(s *Execution) { s.BlockingGap = gap }},
		{name: "another review since", change: asIs, only: "an earlier review", gaps: []string{stored}},
		{
			name: "a run with one finder since", only: "an earlier review", gaps: []string{stored},
			change: func(s *Execution) { s.CrossRequired, s.oneFinder = false, true },
		},
		{name: "no execution on disk", only: "this review", gaps: []string{stored}, change: func(s *Execution) { s.Active = false }},
		{name: "a receipt that names no review", gaps: []string{stored}, change: func(s *Execution) { s.reviewSHA = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			execution := settled
			tc.change(&execution)
			requireEvidence(t, &execution, tc.only, tc.gaps, tc.cleared)
		})
	}
}

func requireEvidence(t *testing.T, execution *Execution, only string, gaps []string, cleared bool) {
	t.Helper()
	receipt := &core.EvidenceReceipt{Insufficient: true, ExecutionOnly: only, Gaps: gaps}
	execution.ApplyEvidence(receipt)
	if receipt.Insufficient == cleared {
		t.Errorf("receipt = %+v, want cleared = %v", receipt, cleared)
	}
	if cleared && !slices.Equal(receipt.Gaps, []string{"a warning"}) {
		t.Errorf("gaps = %v, want the execution's alone gone", receipt.Gaps)
	}
}

func TestTwoReviewersThatLeftNothingAreNamed(t *testing.T) {
	t.Parallel()
	const failures = `,"failures":[{"phase":"x-finder-1","code":"agent-failed"},{"phase":"x-finder-2","code":"timeout"}]`
	for _, tc := range []struct{ name, status, failures, review, want string }{
		{name: "both failed", status: "in-progress", failures: failures, want: "left no review.json: x-finder-1 agent-failed, x-finder-2 timeout"},
		{name: "killed", status: "in-progress", want: "still running, or it was killed"},
		{name: "one left a review", status: "in-progress", failures: failures, review: executionReview},
		{name: "ended, and somebody deleted the file", status: "complete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeExecutionFile(t, dir, "run.json", []byte(`{"execution":{"id":"execution-A","finders":2}}`))
			writeExecutionFile(t, dir, "launcher.json", []byte(`{"execution_id":"execution-A","status":"`+tc.status+`"`+tc.failures+`}`))
			if tc.review != "" {
				writeExecutionFile(t, dir, "review.json", []byte(tc.review))
			}
			requireLeft(t, dir, tc.want)
		})
	}
}

func requireLeft(t *testing.T, dir, want string) {
	t.Helper()
	left := NoReviewLeft(dir)
	switch {
	case want == "" && left != nil:
		t.Fatalf("refused: %v", left)
	case want == "":
		return
	case left == nil || !strings.Contains(left.Message, want) || !left.RunAgain:
		t.Fatalf("refusal = %+v, want %q and a fresh run, since nothing seals this one", left, want)
	case !CheckExecution(dir, nil).Incomplete():
		t.Error("the gate would not name the way on")
	}
}
