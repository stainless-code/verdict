package run

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/evidence"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

type phaseCommander struct {
	act                 func(phase, view string, cmd *core.Command)
	t                   *testing.T
	dir                 string
	cancel              context.CancelFunc
	failPhase           string
	cancelOn            string
	stderr              string
	silentPhase         string
	secondFinding       string
	firstCheckerVerdict string
	calls               map[string]int
	prompts             map[string][]string
	attests             map[string]bool
	finderDoc           string
	phases              []string
	mu                  sync.Mutex
	fail                bool
	failFinders         bool
	placeholder         bool
	silent              bool
	drift               bool
	repair              bool
	crossRepair         bool
	crossBroken         bool
	crossSide           bool
	crossText           bool
	tamper              bool
	distinct            bool
	empty               bool
	outputDir           bool
	sameAs              bool
}

func (p *phaseCommander) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	manifest := readPhaseObject(p.t, filepath.Join(p.dir, "launcher.json"))
	if readcommon.FieldOf(manifest, "status") != "in-progress" {
		p.t.Error("final manifest was committed before launches finished")
	}
	phase, ok := phaseOf(cmd)
	if !ok {
		p.t.Errorf("unexpected argv: %q", cmd.Argv)
		return core.Result{ExitCode: 2}, nil
	}
	attempt := p.record(phase, cmd.Argv[len(cmd.Argv)-1])
	if p.cancelOn == phase && attempt == 1 {
		p.cancel()
		return core.Result{ExitCode: 7}, nil
	}
	return p.writePhase(phase, attempt, cmd), nil
}

func (p *phaseCommander) record(phase, prompt string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.calls == nil {
		p.calls, p.prompts = map[string]int{}, map[string][]string{}
	}
	p.calls[phase]++
	p.prompts[phase] = append(p.prompts[phase], prompt)
	p.phases = append(p.phases, phase)
	return p.calls[phase]
}

func (p *phaseCommander) launched() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.phases)
}

func (p *phaseCommander) reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.phases, p.calls = nil, nil
}

func (p *phaseCommander) phaseCalls(phase string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[phase]
}

func phaseOf(cmd *core.Command) (string, bool) {
	prompt := cmd.Argv[len(cmd.Argv)-1]
	for _, name := range []string{"x-finder-1", "x-finder-2", "x-cross-1", "x-cross-2"} {
		if strings.Contains(prompt, name) {
			return name, true
		}
	}
	return "", false
}

func (p *phaseCommander) writePhase(phase string, attempt int, cmd *core.Command) core.Result {
	p.changeEvidence(phase)
	if p.outputDir {
		p.makeOutputPathADirectory(phase)
	}
	view := p.viewPhase(cmd, phase)
	if res, failed := p.failure(phase, view); failed {
		return res
	}
	writeUnder(p.t, view, p.artifactName(phase), p.artifactBytes(phase, attempt))
	if p.act != nil {
		p.act(phase, view, cmd)
	}
	return core.Result{}
}

func (p *phaseCommander) viewPhase(cmd *core.Command, phase string) string {
	root := filepath.Dir(filepath.Dir(filepath.Dir(p.dir)))
	bundle := filepath.Join(cmd.Dir, ".verdict", "state", filepath.Base(p.dir))
	if cmd.Dir == root {
		p.t.Errorf("cwd = %q, the repository root, not a review snapshot", cmd.Dir)
	}
	if _, err := os.Stat(filepath.Join(bundle, "full.diff")); err != nil {
		p.t.Errorf("cwd %q carries no copy of the bundle: %v", cmd.Dir, err)
	}
	return filepath.Join(bundle, phase)
}

func (p *phaseCommander) failure(phase, view string) (core.Result, bool) {
	finder := strings.HasPrefix(phase, "x-finder-")
	switch {
	case p.fail && phase == "x-finder-1", p.failFinders && finder:
		if p.placeholder {
			writeUnder(p.t, view, reviewFile, `{"schema_version":"1","findings":[]}`)
		}
		return core.Result{ExitCode: 7, Stderr: p.stderr}, true
	case p.silentPhase == phase:
		return core.Result{}, true
	case p.silent && finder:
		return core.Result{Stdout: p.stderr}, true
	case p.failPhase == phase && p.phaseCalls(phase) == 1:
		return core.Result{ExitCode: 7}, true
	}
	return core.Result{}, false
}

func (p *phaseCommander) artifactName(phase string) string {
	if strings.HasPrefix(phase, "x-cross-") {
		return "verdicts.json"
	}
	return reviewFile
}

func (p *phaseCommander) artifactBytes(phase string, attempt int) string {
	if strings.HasPrefix(phase, "x-cross-") {
		return p.crossReview(phase, attempt)
	}
	return p.finderReview(phase, attempt)
}

func (p *phaseCommander) finderReview(phase string, attempt int) string {
	review := p.finderBody(phase, attempt)
	if p.attests[phase] {
		review = strings.TrimSuffix(review, "}") + `,"coverage":[{"file":"a.go","ranges":"all"},` +
			`{"file":"old.go","ranges":"all"},{"file":"notes.txt","ranges":"all"},{"file":"elsewhere.txt","ranges":"all"}]}`
	}
	return review
}

func (p *phaseCommander) finderBody(phase string, attempt int) string {
	if p.finderDoc != "" {
		return p.finderDoc
	}
	if p.repair && attempt == 1 {
		return `{"schema_version":"1","findings":"broken"}`
	}
	if p.empty {
		return `{"schema_version":"1","summary":"> ✅ no findings Reviewed the diff.","findings":[],` + fixtureReceipts + `}`
	}
	if p.secondFinding != "" && phase == "x-finder-2" {
		return strings.ReplaceAll(coordinatorReview, coordinatorFinding, p.secondFinding)
	}
	if p.distinct {
		return strings.ReplaceAll(coordinatorReview, "Changed value breaks the caller.", distinctClaim(phase))
	}
	return coordinatorReview
}

func (p *phaseCommander) makeOutputPathADirectory(phase string) {
	if !strings.HasPrefix(phase, "x-finder-") || p.phaseCalls(phase) != 1 {
		return
	}
	if err := os.MkdirAll(filepath.Join(p.dir, phase, runOutputFile), 0o700); err != nil {
		p.t.Errorf("plant unwritable output path: %v", err)
	}
}

func (p *phaseCommander) crossReview(phase string, attempt int) string {
	request := readPhaseObject(p.t, filepath.Join(p.dir, phase, "request.json"))
	candidates := jq.Elements(readcommon.FieldOf(request, "candidates"))
	results := []any{}
	for _, candidate := range candidates {
		finding := readcommon.FieldOf(candidate, "finding")
		p.assertCrossCandidate(phase, finding)
		results = append(results, p.crossRow(phase, request, candidate, attempt))
	}
	if p.crossBroken || (p.crossRepair && phase == "x-cross-1" && attempt == 1) {
		return `{"results":[]}`
	}
	return jq.PrettyOrdered(jq.NewObj("results", results))
}

func (p *phaseCommander) crossRow(phase string, request *jq.Obj, candidate any, attempt int) *jq.Obj {
	verdict := "confirmed"
	if phase == "x-cross-1" && p.firstCheckerVerdict != "" {
		verdict = p.firstCheckerVerdict
	}
	side, text := p.crossQuote(phase, attempt)
	row := jq.NewObj("sig", readcommon.FieldOf(candidate, "sig"), "verdict", verdict,
		"evidence", "The changed value violates the caller contract.", "quote", jq.NewObj("path", "a.go", "side", side, "line", 1, "text", text))
	if own := jq.Elements(readcommon.FieldOf(request, "own_findings")); p.sameAs && phase == "x-cross-2" && len(own) > 0 {
		row.Set("same_as", readcommon.FieldOf(own[0], "sig"))
	}
	return row
}

func (p *phaseCommander) crossQuote(phase string, attempt int) (side, text string) {
	side, text = "RIGHT", "new line 1"
	first := phase == "x-cross-1" && attempt == 1
	if first && p.crossSide {
		side = "new"
	}
	if first && p.crossText {
		text = "a line the diff never carried"
	}
	return side, text
}

func coordinatorFixture(t *testing.T) (*core.RunRequest, *phaseCommander) {
	t.Helper()
	root := fixtureRoot(t)
	dir := bundleDir(root)
	writeCapture(t, dir, `{"schema_version":"1"}`)
	writeUnder(t, dir, "PR.json", `{"headRefOid":"head"}`)
	writeUnder(t, dir, "procedure.md", "authoritative procedure")
	commander := &phaseCommander{t: t, dir: dir}
	req := request(root, commander)
	req.RoundsRaw = "1"
	return req, commander
}

func readPhaseObject(t *testing.T, path string) *jq.Obj {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	value, err := jq.DecodeOrdered(raw)
	if err != nil {
		t.Fatal(err)
	}
	obj, ok := value.(*jq.Obj)
	if !ok {
		t.Fatal("not an object")
	}
	return obj
}

func TestCoordinatorIsolatesAndCrossesBothOrigins(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	if _, ref := TwoFinders(t.Context(), req); ref != nil {
		t.Fatalf("%v manifest=%s", ref, jq.Compact(readPhaseObject(t, filepath.Join(commander.dir, "launcher.json"))))
	}
	assertPhaseGroups(t, commander.launched(),
		[]string{"x-finder-1", "x-finder-2"}, []string{"x-cross-1", "x-cross-2"})
	assertCoordinatorArtifacts(t, commander.dir)
}

func assertPhaseGroups(t *testing.T, phases []string, groups ...[]string) {
	t.Helper()
	at := 0
	for _, group := range groups {
		at = matchPhaseGroup(t, phases, at, group)
	}
	if at != len(phases) {
		t.Fatalf("launches = %v, want %v", phases, groups)
	}
}

func matchPhaseGroup(t *testing.T, phases []string, at int, group []string) int {
	t.Helper()
	remaining := slices.Clone(group)
	for range group {
		if at >= len(phases) {
			t.Fatalf("launches = %v, want one of %v next", phases, group)
		}
		found := slices.Index(remaining, phases[at])
		if found < 0 {
			t.Fatalf("launch %d is %q, want one of %v (log %v)", at, phases[at], group, phases)
		}
		remaining = slices.Delete(remaining, found, found+1)
		at++
	}
	return at
}

func assertCoordinatorArtifacts(t *testing.T, dir string) {
	t.Helper()
	review := readPhaseObject(t, filepath.Join(dir, "review.json"))
	if len(jq.Elements(readcommon.FieldOf(review, "findings"))) != 1 {
		t.Fatal("exact duplicate was not merged")
	}
	plan := readPhaseObject(t, filepath.Join(dir, "verification", "plan.json"))
	checks := jq.Elements(readcommon.FieldOf(plan, "checks"))
	if len(checks) != 2 || readcommon.FieldOf(checks[0], "origin") != "finder-1" || readcommon.FieldOf(checks[0], "checker") != "finder-2" ||
		readcommon.FieldOf(checks[1], "origin") != "finder-2" || readcommon.FieldOf(checks[1], "checker") != "finder-1" {
		t.Fatalf("checks = %s", jq.Compact(checks))
	}
	manifest := readPhaseObject(t, filepath.Join(dir, "launcher.json"))
	if readcommon.FieldOf(manifest, "status") != "complete" {
		t.Fatalf("manifest = %s", jq.Compact(manifest))
	}
	assertFinderProcedures(t, dir)
}

func assertFinderProcedures(t *testing.T, dir string) {
	t.Helper()
	for _, phase := range []string{"x-finder-1", "x-finder-2"} {
		raw, err := os.ReadFile(filepath.Join(dir, phase, "procedure.md"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), ".verdict/state/"+filepath.Base(dir)+"/"+phase+"/review.json") || strings.Contains(string(raw), "<bundle>") {
			t.Fatalf("procedure output is not isolated: %s", raw)
		}
	}
}

func TestCoordinatorFailedFinderIsPartial(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	commander.fail = true
	_, ref := TwoFinders(t.Context(), req)
	if ref == nil || ref.Code != "review-insufficient" {
		t.Fatalf("refusal = %v", ref)
	}
	assertPhaseGroups(t, commander.launched(), []string{"x-finder-1", "x-finder-2"}, []string{"x-cross-1"})
	manifest := readPhaseObject(t, filepath.Join(commander.dir, "launcher.json"))
	if readcommon.FieldOf(manifest, "status") != "partial" {
		t.Fatal("failed finder completed execution")
	}
}

func TestCoordinatorDriftStopsBeforeNextPhase(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	commander.drift = true
	commander.repair = true
	req.RoundsRaw = "2"
	_, ref := TwoFinders(t.Context(), req)
	if ref == nil || ref.Code != "stale-review-artifact" {
		t.Fatalf("refusal = %v", ref)
	}
	for _, phase := range commander.launched() {
		if strings.HasPrefix(phase, "x-cross-") {
			t.Fatalf("drift crossed: %v", commander.launched())
		}
	}
	manifest := readPhaseObject(t, filepath.Join(commander.dir, "launcher.json"))
	if readcommon.FieldOf(manifest, "status") != "in-progress" {
		t.Fatal("drift committed final manifest")
	}
}

func TestCoordinatorRepairsFinderIndependently(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	req.RoundsRaw = "2"
	commander.repair = true
	if _, ref := TwoFinders(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	assertPhaseGroups(t, commander.launched(),
		[]string{"x-finder-1", "x-finder-1", "x-finder-2", "x-finder-2"}, []string{"x-cross-1", "x-cross-2"})
}

func TestCoordinatorRepairsCrossAtMostOnce(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	req.RoundsRaw = "5"
	commander.crossRepair = true
	if _, ref := TwoFinders(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	assertPhaseGroups(t, commander.launched(),
		[]string{"x-finder-1", "x-finder-2"}, []string{"x-cross-1", "x-cross-1", "x-cross-2"})
}

func TestCoordinatorRepairsCrossQuoteSide(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	req.RoundsRaw = "2"
	commander.crossSide = true
	if _, ref := TwoFinders(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	prompts := commander.prompts["x-cross-1"]
	if len(prompts) != 2 {
		t.Fatalf("x-cross-1 launched %d times, want 2", len(prompts))
	}
	sides := "RIGHT (a line on the new side of the diff) or LEFT (a deleted line on the old side)"
	if !strings.Contains(prompts[0], "where side is "+sides+".") {
		t.Errorf("first directive does not name the sides:\n%s", prompts[0])
	}
	for _, want := range []string{
		`{"path":"$.results[0].quote.side","code":"bad-enum","level":"error",` +
			`"message":"unknown quote side \"new\"","fix":"use ` + sides + `"}`,
	} {
		if !strings.Contains(prompts[1], want) {
			t.Errorf("repair prompt lacks %s:\n%s", want, prompts[1])
		}
	}
	manifest := readPhaseObject(t, filepath.Join(commander.dir, "launcher.json"))
	if failures := jq.Elements(readcommon.FieldOf(manifest, "failures")); len(failures) != 0 {
		t.Fatalf("failures = %v, want none", failures)
	}
}

func TestCoordinatorCrossRepairNamesEveryProblemAtOnce(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	req.RoundsRaw = "2"
	commander.crossSide, commander.crossText = true, true
	if _, ref := TwoFinders(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	prompts := commander.prompts["x-cross-1"]
	if len(prompts) != 2 {
		t.Fatalf("x-cross-1 launched %d times, want 2", len(prompts))
	}
	for _, want := range []string{
		`{"path":"$.results[0].quote.side","code":"bad-enum","level":"error","message":"unknown quote side \"new\""`,
		`{"path":"$.results[0].quote","code":"quote-mismatch","level":"error",` +
			`"message":"quote does not match full.diff at \"a.go\":1 (text-differs)"`,
	} {
		if !strings.Contains(prompts[1], want) {
			t.Errorf("repair prompt lacks %s:\n%s", want, prompts[1])
		}
	}
}

func TestCrossQuoteSideHasNoDefault(t *testing.T) {
	t.Parallel()
	quote := jq.NewObj("path", "a.go", "line", json.Number("1"), "text", "new line 1")
	problems := crossQuoteProblems(evidence.IndexDiff(nil), "$.results[0].quote", "confirmed", quote)
	if len(problems) != 1 || problems[0].Code != "wrong-type" || problems[0].Path != "$.results[0].quote" {
		t.Fatalf("problems = %+v, want one wrong-type quote problem", problems)
	}
}

func TestCrossQuoteNamesUnknownKeysWithTheSide(t *testing.T) {
	t.Parallel()
	quote := jq.NewObj("path", "a.go", "side", "new", "line", json.Number("1"), "text", "x", "note", "y")
	problems := crossQuoteProblems(evidence.IndexDiff(nil), "$.results[0].quote", "insufficient", quote)
	got := make([]string, 0, len(problems))
	for _, p := range problems {
		got = append(got, p.Path+" "+p.Code)
	}
	want := []string{`$.results[0].quote["note"] unknown-field`, "$.results[0].quote.side bad-enum"}
	if !slices.Equal(got, want) {
		t.Fatalf("problems = %q, want %q", got, want)
	}
}

func TestCrossRowNamesEveryIdentityProblem(t *testing.T) {
	t.Parallel()
	row := jq.NewObj("sig", "s", "checker", "finder-1", "same_as", json.Number("7"))
	problems := assignCrossRows([]any{row}, "finder-2", []any{jq.NewObj("sig", "s")})
	got := make([]string, 0, len(problems))
	for _, p := range problems {
		got = append(got, p.Path+" "+p.Code)
	}
	want := []string{"$.results[0].checker bad-enum", "$.results[0].same_as wrong-type"}
	if !slices.Equal(got, want) {
		t.Fatalf("problems = %q, want %q", got, want)
	}
}

func TestCoordinatorCrossRepairNamesTheMissingRow(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	req.RoundsRaw = "2"
	commander.crossRepair = true
	if _, ref := TwoFinders(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	prompts := commander.prompts["x-cross-1"]
	if len(prompts) != 2 {
		t.Fatalf("x-cross-1 launched %d times, want 2", len(prompts))
	}
	want := `{"path":"$.results","code":"missing-field","level":"error",` +
		`"message":"no row answers requested signature \"b02621c6e34339ac215c21bbc73527b558e69185\"",` +
		`"fix":"add one row for that signature from request.json"}`
	if !strings.Contains(prompts[1], want) {
		t.Errorf("repair prompt lacks %s:\n%s", want, prompts[1])
	}
}

func TestCoordinatorExhaustsCrossRepairWithoutExtraLaunches(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	req.RoundsRaw = "5"
	commander.crossBroken = true
	_, ref := TwoFinders(t.Context(), req)
	if ref == nil || ref.Code != "review-insufficient" {
		t.Fatalf("refusal = %v", ref)
	}
	assertPhaseGroups(t, commander.launched(),
		[]string{"x-finder-1", "x-finder-2"}, []string{"x-cross-1", "x-cross-1", "x-cross-2", "x-cross-2"})
}

func TestCoordinatorIncompleteExecutionNamesTheResume(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	req.RoundsRaw = "2"
	commander.crossBroken = true
	resp, ref := TwoFinders(t.Context(), req)
	if ref == nil || ref.Code != "review-insufficient" || len(ref.Problems) != 0 {
		t.Fatalf("refusal = %v", ref)
	}
	want := "execution: execution manifest is incomplete; failed: x-cross-1 cross-incomplete; x-cross-2 cross-incomplete; " +
		"continue it with --resume: the phases that passed are reused and only the failed ones launch again"
	if ref.Message != want || !ref.ReviewersUnfinished {
		t.Fatalf("message = %q (reviewers unfinished: %v), want %q", ref.Message, ref.ReviewersUnfinished, want)
	}
	if resp == nil || !resp.Resumable {
		t.Fatalf("response = %+v, want resumable", resp)
	}
}

func TestCauseLinesNeverResumeAnExecutionResumeRefuses(t *testing.T) {
	t.Parallel()
	c := &coordinator{failures: []any{jq.NewObj(keyPhase, "x-cross-1", "code", "cross-incomplete")}}
	want := "; failed: x-cross-1 cross-incomplete; it cannot be resumed, so re-run without --resume to start a fresh execution"
	if got := c.causeLines(); got != want {
		t.Fatalf("causeLines = %q, want %q", got, want)
	}
}

func TestCoordinatorDetectsChangedCompletedFinder(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	commander.tamper = true
	_, ref := TwoFinders(t.Context(), req)
	if ref == nil || ref.Code != "stale-review-artifact" {
		t.Fatalf("refusal = %v", ref)
	}
	if _, err := os.Stat(filepath.Join(commander.dir, "verification", "verdicts.json")); !os.IsNotExist(err) {
		t.Fatalf("tampered execution published verdicts: %v", err)
	}
	launched := commander.launched()
	if slices.Contains(launched, "x-finder-1") == false || slices.Contains(launched, "x-finder-2") == false {
		t.Fatalf("detection skipped a finder: %v", launched)
	}
}

func TestCoordinatorManifestBindsPrivateRepairArtifacts(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	req.RoundsRaw = "2"
	commander.repair = true
	if _, ref := TwoFinders(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	manifest := readPhaseObject(t, filepath.Join(commander.dir, "launcher.json"))
	artifacts := readcommon.FieldOf(manifest, "artifacts")
	key := "x-finder-1/.run.rounds/01.review.json"
	if got := readcommon.FieldOf(artifacts, key); got != "770bb888faf96d0ccaea1b97d2e1e7693b2dc270b53d5413f68d25d85e31c088" {
		t.Fatalf("repair artifact digest = %v", got)
	}
}

func distinctClaim(phase string) string {
	if phase == "x-finder-1" {
		return "First finder defect."
	}

	return "Second finder defect."
}

func oppositeClaim(phase string) string {
	if phase == "x-cross-1" {
		return "Second finder defect."
	}

	return "First finder defect."
}

func TestCoordinatorCrossDispatchesOnlyOppositeCandidates(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	commander.distinct = true
	if _, ref := TwoFinders(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	assertPhaseGroups(t, commander.launched(),
		[]string{"x-finder-1", "x-finder-2"}, []string{"x-cross-1", "x-cross-2"})
}

func (p *phaseCommander) changeEvidence(phase string) {
	if p.tamper && strings.HasPrefix(phase, "x-cross-") && p.phaseCalls(phase) == 1 {
		writeUnder(p.t, filepath.Join(p.dir, "x-finder-1"), "review.json", `{"changed":true}`)
	}
	if p.drift {
		writeUnder(p.t, p.dir, "full.diff", fixtureDiff+"\n")
	}
}

func (p *phaseCommander) assertCrossCandidate(phase string, finding any) {
	expected := "Changed value breaks the caller."
	if p.secondFinding != "" && phase == "x-cross-1" {
		expected = jq.StrOf(readcommon.FieldOf(unionInput(p.t, p.secondFinding), "claim"))
	} else if p.distinct {
		expected = oppositeClaim(phase)
	}
	if readcommon.FieldOf(finding, "claim") != expected {
		p.t.Error("selected claim missing from cross batch")
	}
}

func TestCoordinatorPublishesExecutionSummary(t *testing.T) {
	t.Parallel()
	req, _ := coordinatorFixture(t)
	response, ref := TwoFinders(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	execution := response.Data.Execution
	if execution == nil || execution.Counts == nil || execution.ID == "" || execution.Status != "complete" || execution.Counts.Completed != 2 || execution.Counts.Confirmed != 2 {
		t.Fatalf("execution = %+v", execution)
	}
}

func TestCoordinatorPublishesPartialFailures(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	commander.fail = true
	response, ref := TwoFinders(t.Context(), req)
	if ref == nil || ref.Code != "review-insufficient" {
		t.Fatalf("refusal = %v", ref)
	}
	execution := response.Data.Execution
	if execution == nil || execution.Counts == nil || execution.Status != "partial" || execution.Counts.Completed != 1 || len(execution.Failures) != 1 {
		t.Fatalf("execution = %+v", execution)
	}
	if execution.Failures[0].Phase != "x-finder-1" || execution.Failures[0].Code != "agent-failed" {
		t.Fatalf("failures = %+v", execution.Failures)
	}
}

func missingExecutionCoordinator(t *testing.T, launcher func(t *testing.T, dir string)) *coordinator {
	t.Helper()
	req, commander := coordinatorFixture(t)
	writeCapture(t, commander.dir, `{"schema_version":"1","finders":0}`)
	launcher(t, commander.dir)
	return &coordinator{
		st: &state{req: req}, dir: commander.dir, id: "execution-A",
		snapshot: executionSnapshot{}, failures: []any{},
		response: &core.RunResponse{
			Repo: req.Repo, Pr: req.Pr, At: "2026-01-01T00:00:00Z",
			Data: &core.RunData{Agent: "claude", Bundle: commander.dir},
		},
	}
}

func assertMissingExecutionResponse(t *testing.T, c *coordinator) {
	t.Helper()
	execution := c.response.Data.Execution
	if execution == nil {
		t.Fatal("response carries no execution envelope")
	}
	if execution.Counts != nil {
		t.Fatalf("counts = %+v, want null for an execution the bundle no longer records", execution.Counts)
	}
	if execution.Status != "partial" {
		t.Fatalf("status = %q, want partial: a run without an execution marker is not complete", execution.Status)
	}
	want := core.RunPhaseFailure{Phase: "execution", Code: "agent-record-failed"}
	if !slices.Contains(execution.Failures, want) {
		t.Fatalf("failures = %+v, want %+v", execution.Failures, want)
	}
}

type launcherCase struct {
	launcher func(t *testing.T, dir string)
	name     string
}

func TestCoordinatorReportsMissingExecutionWithoutPanicking(t *testing.T) {
	t.Parallel()
	cases := []launcherCase{
		{name: "launcher keeps a complete status but loses the execution id", launcher: func(t *testing.T, dir string) {
			t.Helper()
			writeUnder(t, dir, "launcher.json", `{"schema_version":"2","status":"complete"}`)
		}},
		{name: "launcher is gone", launcher: func(t *testing.T, dir string) {
			t.Helper()
			writeUnder(t, dir, "launcher.json", `{"schema_version":"2","execution_id":"execution-A","status":"complete"}`)
			if err := os.Remove(filepath.Join(dir, "launcher.json")); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := missingExecutionCoordinator(t, tc.launcher)
			c.executionResponse()
			assertMissingExecutionResponse(t, c)
		})
	}
}

func TestCoordinatorRefusesMissingExecution(t *testing.T) {
	t.Parallel()
	c := missingExecutionCoordinator(t, func(t *testing.T, dir string) {
		t.Helper()
		writeUnder(t, dir, "launcher.json", `{"schema_version":"2","status":"complete"}`)
	})
	c.executionResponse()
	ref := c.executionRefusal()
	if ref == nil || ref.Code != "agent-record-failed" {
		t.Fatalf("refusal = %v, want agent-record-failed", ref)
	}
	if !strings.Contains(ref.Message, "recorded no execution") || !strings.Contains(ref.Message, "re-run the launch") {
		t.Fatalf("message = %q, want the missing execution and its remedy", ref.Message)
	}
	assertMissingExecutionResponse(t, c)
}

func TestCoordinatorRefusesSessionResumePerAgent(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		agent       string
		passThrough []string
		refused     bool
	}{
		{"codex resume subcommand", "codex", []string{"resume", "--last"}, true},
		{"codex config override", "codex", []string{"-c", `model_reasoning_effort="high"`}, false},
		{"codex sandbox short flag", "codex", []string{"-s", "workspace-write"}, false},
		{"claude continue flag", "claude", []string{"-c"}, true},
		{"claude resume flag", "claude", []string{"--resume", "execution-A"}, true},
		{"opencode continue flag", "opencode", []string{"-c"}, true},
		{"opencode fork session", "opencode", []string{"--fork"}, true},
		{"opencode named session", "opencode", []string{"-s", "sess-1"}, true},
		{"pi continue flag", "pi", []string{"-c"}, true},
		{"pi fork session", "pi", []string{"--fork", "sess-1"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertResumePassThrough(t, tc.agent, tc.passThrough, tc.refused)
		})
	}
}

func assertResumePassThrough(t *testing.T, agent string, passThrough []string, refused bool) {
	t.Helper()
	req, commander := coordinatorFixture(t)
	req.Agent, req.PassThrough, req.AllowAgentShell = agent, passThrough, true
	_, ref := TwoFinders(t.Context(), req)
	if refused {
		if ref == nil || ref.Code != "bad-flags" || len(commander.launched()) != 0 {
			t.Fatalf("refusal = %v, launches = %v", ref, commander.launched())
		}
		return
	}
	if ref != nil {
		t.Fatalf("pass-through refused: %v", ref)
	}
	assertPhaseGroups(t, commander.launched(),
		[]string{"x-finder-1", "x-finder-2"}, []string{"x-cross-1", "x-cross-2"})
}

func TestCoordinatorHandsOffTheAggregateBundle(t *testing.T) {
	t.Parallel()
	req, commander := completedExecution(t)
	commander.reset()
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	if want := "record the review with verdict record acme/app local-supersede"; response.Next != want {
		t.Fatalf("next = %q, want %q", response.Next, want)
	}
}

const providerError = "API Error: 402 Credit balance is too low sk-live-abcdef0123456789"

func TestCoordinatorSurfacesTheAgentErrorWhenEveryFinderFails(t *testing.T) {
	req, commander := coordinatorFixture(t)
	commander.failFinders, commander.stderr = true, providerError
	req.Environ = []string{"ANTHROPIC_API_KEY=sk-live-abcdef0123456789"}
	response, ref := TwoFinders(t.Context(), req)
	if ref == nil || ref.Code != "agent-failed" {
		t.Fatalf("refusal = %v, want agent-failed", ref)
	}
	if !strings.Contains(ref.Message, "exited 7") || !strings.Contains(ref.Message, "402 Credit balance is too low") {
		t.Fatalf("message hides the cause: %q", ref.Message)
	}
	if strings.Contains(ref.Message, "sk-live-abcdef0123456789") {
		t.Fatalf("message leaks the key: %q", ref.Message)
	}
	if response == nil || response.Exit != 7 {
		t.Fatalf("response = %+v, want the agent's exit 7 preserved", response)
	}
}

func TestCoordinatorKeepsNoArtifactWhenEveryFinderWritesNothing(t *testing.T) {
	req, commander := coordinatorFixture(t)
	commander.silent, commander.stderr = true, "I could not write review.json: permission to use Write was denied"
	_, ref := TwoFinders(t.Context(), req)
	if ref == nil || ref.Code != "no-review-artifact" {
		t.Fatalf("refusal = %v, want no-review-artifact", ref)
	}
	if !strings.Contains(ref.Message, "permission to use Write was denied") {
		t.Fatalf("message hides the cause: %q", ref.Message)
	}
}

func TestCoordinatorPartialExecutionNamesTheFailedFinder(t *testing.T) {
	req, commander := coordinatorFixture(t)
	commander.fail, commander.stderr = true, providerError
	_, ref := TwoFinders(t.Context(), req)
	if ref == nil || ref.Code != "review-insufficient" {
		t.Fatalf("refusal = %v", ref)
	}
	if !strings.Contains(ref.Message, "x-finder-1 agent-failed: ") || !strings.Contains(ref.Message, "402 Credit balance") {
		t.Fatalf("message hides the failed finder's cause: %q", ref.Message)
	}
}

func TestCoordinatorPartialFailureNeverLeaksTheAgentExit(t *testing.T) {
	for _, phase := range []string{"x-finder-2", "x-cross-2"} {
		t.Run(phase, func(t *testing.T) { checkPartialExit(t, phase) })
	}
}

func checkPartialExit(t *testing.T, phase string) {
	t.Helper()
	req, commander := coordinatorFixture(t)
	commander.failPhase = phase
	commander.empty = phase == "x-finder-2"
	commander.distinct = !commander.empty
	response, ref := TwoFinders(t.Context(), req)
	if ref == nil || ref.Code != "review-insufficient" {
		t.Fatalf("refusal = %v, want review-insufficient", ref)
	}
	if response == nil || response.Exit != 0 {
		t.Fatalf("response exit = %+v, want 0 for a non-agent-failed refusal", response)
	}
}

func TestCoordinatorPlaceholderDoesNotHideAFailedFinder(t *testing.T) {
	req, commander := coordinatorFixture(t)
	commander.failFinders, commander.placeholder, commander.stderr = true, true, providerError
	response, ref := TwoFinders(t.Context(), req)
	if ref == nil || ref.Code != "agent-failed" {
		t.Fatalf("refusal = %v, want agent-failed", ref)
	}
	if response == nil || response.Exit != 7 {
		t.Fatalf("response = %+v, want the agent's exit 7", response)
	}
}

func TestCoordinatorNamesEveryFailedFinderAndPrefersTheAgentError(t *testing.T) {
	req, commander := coordinatorFixture(t)
	commander.fail, commander.silentPhase, commander.stderr = false, "x-finder-1", providerError
	commander.failPhase = "x-finder-2"
	_, ref := TwoFinders(t.Context(), req)
	if ref == nil || ref.Code != "agent-failed" {
		t.Fatalf("refusal = %v, want agent-failed to lead no-review-artifact", ref)
	}
	for _, want := range []string{"x-finder-1 no-review-artifact: ", "x-finder-2 agent-failed: "} {
		if !strings.Contains(ref.Message, want) {
			t.Fatalf("message omits %q: %q", want, ref.Message)
		}
	}
}

func TestCoordinatorSanitizesTheAgentOutput(t *testing.T) {
	leak := "\x1b[31mAuthorization: Bearer eyJhbGciOiJIUzI1NiJ9.secret\x1b[0m key=sk-ant-api03-12345678901234567890"
	for name, output := range map[string]string{
		"whole":       leak,
		"cut":         leak + strings.Repeat("y", messageTailCap-30),
		"url":         "fetch https://user:hunter2pass@host.example/path failed",
		"long-before": strings.Repeat("z", 64<<10) + leak,
		"left-edge":   "sk-ant-api03-12345678901234567890Authorization: " + strings.Repeat("A", 16343),
	} {
		t.Run(name, func(t *testing.T) { checkSanitized(t, output) })
	}
}

func checkSanitized(t *testing.T, output string) {
	t.Helper()
	req, commander := coordinatorFixture(t)
	commander.failFinders, commander.stderr = true, output
	_, ref := TwoFinders(t.Context(), req)
	if ref == nil || ref.Code != "agent-failed" {
		t.Fatalf("refusal = %v", ref)
	}
	for _, bad := range []string{"eyJ", "api03", "12345678901234567890", "hunter2pass", "\x1b", "Bearer e"} {
		if strings.Contains(ref.Message, bad) {
			t.Fatalf("message leaks %q: %q", bad, ref.Message)
		}
	}
}

func failedOutcome(code string) discoveryOutcome {
	return discoveryOutcome{failure: code, cause: &core.RefusalError{Code: code, Message: code + " cause"}}
}

type allFailedCase struct {
	name, want string
	outcomes   []discoveryOutcome
	skipped    []bool
}

func TestAllFindersFailedCountsOnlyAgentFailures(t *testing.T) {
	pair := func(a, b string) []discoveryOutcome { return []discoveryOutcome{failedOutcome(a), failedOutcome(b)} }
	tests := []allFailedCase{
		{"both stale", "", pair("stale-review-artifact", "stale-review-artifact"), nil},
		{"both malformed", "", pair("bad-review-input", "bad-review-input"), nil},
		{"one stale one dead", "", pair("stale-review-artifact", "agent-failed"), nil},
		{"one survived", "", []discoveryOutcome{{}, failedOutcome("agent-failed")}, nil},
		{"one reused", "", pair("agent-failed", "agent-failed"), []bool{true, false}},
		{"both dead", "agent-failed", pair("agent-failed", "agent-failed"), nil},
		{"agent error leads a missing artifact", "agent-timeout", pair("no-review-artifact", "agent-timeout"), nil},
		{"both wrote nothing", "no-review-artifact", pair("no-review-artifact", "no-review-artifact"), nil},
		{"identity probe failed", "agent-mismatch", pair("agent-mismatch", "agent-mismatch"), nil},
		{"not installed", "agent-missing", pair("agent-missing", "agent-missing"), nil},
		{"both seeds refused", "seed-path-unsafe", pair("seed-path-unsafe", "seed-path-unsafe"), nil},
		{
			"both sandboxes refused", "review-sandbox-unavailable",
			pair("review-sandbox-unavailable", "review-sandbox-unavailable"), nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { checkAllFailed(t, &tc) })
	}
}

func checkAllFailed(t *testing.T, tc *allFailedCase) {
	t.Helper()
	skipped := tc.skipped
	if skipped == nil {
		skipped = make([]bool, len(tc.outcomes))
	}
	ref := (&coordinator{}).allFindersFailed(tc.outcomes, skipped)
	if tc.want == "" && ref != nil {
		t.Fatalf("refusal = %v, want none: the execution still has a review to judge", ref)
	}
	if tc.want != "" && (ref == nil || ref.Code != tc.want) {
		t.Fatalf("refusal = %v, want %s", ref, tc.want)
	}
}

func TestCoordinatorStartRefusesCaptureBeforeSpend(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	captured := &config.RunState{Resolved: &config.Resolved{Defaults: config.ResolvedDefaults{
		Values: config.EffectiveDefaults{Finders: 3},
	}}}
	c := &coordinator{st: &state{req: &core.RunRequest{}}, dir: dir}
	ref := c.start(t.Context(), captured)
	if ref == nil || ref.Code != "bad-flags" ||
		ref.Message != "captured finders must be 1 or 2; re-fetch the bundle" {
		t.Fatalf("start refusal = %v, want the capture refusal bad-flags", ref)
	}
	if _, err := os.Stat(filepath.Join(dir, "launcher.json")); !os.IsNotExist(err) {
		t.Errorf("launcher.json stat = %v, want no manifest published after a refused capture", err)
	}
}

func TestValidateAggregateNeverApprovesARefusal(t *testing.T) {
	req, commander := completedExecution(t)
	dir := commander.dir
	base := readPhaseObject(t, filepath.Join(dir, "review.json"))
	for _, tc := range []validateAggregateCase{
		{
			name:   "happy aggregate reaches the gate aggregated",
			mutate: func(*testing.T, *jq.Obj) {},
		},
		{
			name: "bundle check refusal propagates",
			mutate: func(_ *testing.T, review *jq.Obj) {
				review.Set("suppressed", "not-an-array")
			},
			wantCode: "bad-suppression", wantMessage: "suppressed must be an array",
		},
		{
			name:            "coverage refusal propagates",
			requireCoverage: true,
			mutate: func(_ *testing.T, review *jq.Obj) {
				review.Delete("coverage")
			},
			wantCode: "coverage-incomplete", wantMessage: msgNoCoverage,
		},
		{
			name: "shape refusal propagates", mutate: bogusSeverityFinding,
			wantCode: "bad-review-input", wantMessage: "problem(s)",
		},
		{
			name: "insufficient evidence refusal propagates",
			mutate: func(_ *testing.T, review *jq.Obj) {
				review.Delete("receipts")
			},
			wantCode: "review-insufficient", wantMessage: "evidence error(s)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkValidateAggregate(t, req, dir, base, tc)
		})
	}
}

type validateAggregateCase struct {
	mutate          func(*testing.T, *jq.Obj)
	name            string
	wantCode        string
	wantMessage     string
	requireCoverage bool
}

func bogusSeverityFinding(t *testing.T, review *jq.Obj) {
	t.Helper()
	findings := jq.Elements(readcommon.FieldOf(review, "findings"))
	if len(findings) == 0 {
		t.Fatalf("aggregate review carries %d findings, want at least one to corrupt", len(findings))
	}
	finding, ok := findings[0].(*jq.Obj)
	if !ok {
		t.Fatalf("aggregate finding 0 = %T, want an object", findings[0])
	}
	cloned := finding.Clone()
	cloned.Set("severity", "bogus")
	rows := append([]any(nil), findings...)
	rows[0] = cloned
	review.Set("findings", rows)
}

func checkValidateAggregate(t *testing.T, req *core.RunRequest, dir string, base *jq.Obj, tc validateAggregateCase) {
	t.Helper()
	review := base.Clone()
	tc.mutate(t, review)
	local := *req
	local.RequireCoverage = tc.requireCoverage
	c := &coordinator{
		st: &state{req: &local}, dir: dir, review: review, failures: []any{},
		response: &core.RunResponse{
			Repo: req.Repo, Pr: req.Pr,
			Data: &core.RunData{Agent: "claude", Bundle: dir},
		},
	}
	ref := c.validateAggregate()
	if tc.wantCode == "" {
		assertAggregateAccepted(t, c, ref)
		return
	}
	assertAggregateRefused(t, c, ref, tc)
}

func assertAggregateAccepted(t *testing.T, c *coordinator, ref *core.RefusalError) {
	t.Helper()
	if ref != nil {
		t.Fatalf("validateAggregate refused: %v", ref)
	}
	if want := "record the review with verdict record acme/app local-supersede"; c.response.Next != want {
		t.Fatalf("next = %q, want %q once the aggregate passes every refusal", c.response.Next, want)
	}
}

func assertAggregateRefused(t *testing.T, c *coordinator, ref *core.RefusalError, tc validateAggregateCase) {
	t.Helper()
	if ref == nil || ref.Code != tc.wantCode || !strings.Contains(ref.Message, tc.wantMessage) {
		t.Fatalf("refusal = %v, want %s containing %q", ref, tc.wantCode, tc.wantMessage)
	}
	if c.response.Next != "" {
		t.Errorf("next = %q, want no aggregation behind a refusal", c.response.Next)
	}
}

func TestRecordDiscoveriesKeepsTheLastResponse(t *testing.T) {
	t.Parallel()
	respA := &core.RunResponse{Repo: "a"}
	respB := &core.RunResponse{Repo: "b"}
	t.Run("last non-nil wins", func(t *testing.T) {
		t.Parallel()
		checkRecordDiscoveries(t, []*core.RunResponse{respA, nil, respB}, respB)
	})
	t.Run("trailing nil keeps the earlier response", func(t *testing.T) {
		t.Parallel()
		checkRecordDiscoveries(t, []*core.RunResponse{respA, nil}, respA)
	})
	t.Run("only nil leaves none", func(t *testing.T) {
		t.Parallel()
		checkRecordDiscoveries(t, []*core.RunResponse{nil, nil}, nil)
	})
}

func checkRecordDiscoveries(t *testing.T, responses []*core.RunResponse, want *core.RunResponse) {
	t.Helper()
	outcomes := make([]discoveryOutcome, len(responses))
	for i, resp := range responses {
		outcomes[i].response = resp
	}
	c := &coordinator{reviews: make([]*jq.Obj, len(responses)), failures: []any{}}
	if ref := c.recordDiscoveries(outcomes, make([]bool, len(responses))); ref != nil {
		t.Fatalf("recordDiscoveries refused: %v", ref)
	}
	if c.response != want {
		t.Errorf("response = %+v, want %+v", c.response, want)
	}
}

func driftedSnapshot(t *testing.T, dir string) executionSnapshot {
	t.Helper()
	writeUnder(t, dir, "full.diff", fixtureDiff)
	return executionSnapshot{"full.diff": strings.Repeat("0", 64)}
}

func TestCheckpointReturnsTheCheckRefusalBeforePhaseLinks(t *testing.T) {
	t.Parallel()
	t.Run("drifted snapshot refusal wins over clean links", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		c := &coordinator{dir: dir, snapshot: driftedSnapshot(t, dir)}
		clean := t.TempDir()
		writeUnder(t, clean, "review.json", "{}\n")
		ref := c.checkpoint(clean)()
		if ref == nil || ref.Code != "stale-review-artifact" ||
			ref.Message != "execution snapshot changed: full.diff" {
			t.Fatalf("checkpoint refusal = %v, want the snapshot drift refusal", ref)
		}
	})
	t.Run("clean snapshot still rejects unsafe phase links", func(t *testing.T) {
		t.Parallel()
		c := &coordinator{dir: t.TempDir(), snapshot: executionSnapshot{}}
		ref := c.checkpoint(phaseDirWithLink(t))()
		if ref == nil || ref.Code != "agent-record-failed" ||
			ref.Message != "phase contains an unsafe artifact" {
			t.Fatalf("checkpoint refusal = %v, want the unsafe phase links refusal", ref)
		}
	})
}

func phaseDirWithLink(t *testing.T) string {
	t.Helper()
	output := t.TempDir()
	target := filepath.Join(t.TempDir(), "target.txt")
	if err := os.WriteFile(target, []byte("target\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(output, "link")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	return output
}

func TestMergeCrossReturnsFatalOtherwiseChecksDrift(t *testing.T) {
	t.Parallel()
	t.Run("fatal outcome reaches the caller", func(t *testing.T) {
		t.Parallel()
		c := &coordinator{
			st: &state{req: &core.RunRequest{}}, dir: t.TempDir(),
			snapshot: executionSnapshot{}, binding: jq.NewObj(), failures: []any{},
		}
		fatal := &core.RefusalError{Code: "agent-record-failed", Message: "cross launch broke"}
		ref := c.mergeCross(t.Context(), []crossOutcome{{ref: fatal}})
		if ref != fatal {
			t.Fatalf("mergeCross refusal = %v, want the fatal outcome %v", ref, fatal)
		}
	})
	t.Run("clean outcomes still face the snapshot check", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		c := &coordinator{
			st: &state{req: &core.RunRequest{}}, dir: dir,
			snapshot: driftedSnapshot(t, dir), binding: jq.NewObj(), failures: []any{},
		}
		ref := c.mergeCross(t.Context(), []crossOutcome{{}})
		if ref == nil || ref.Code != "stale-review-artifact" ||
			ref.Message != "execution snapshot changed: full.diff" {
			t.Fatalf("mergeCross refusal = %v, want the snapshot drift refusal", ref)
		}
	})
}

func recordCrossOutcome(t *testing.T, outcomeRef *core.RefusalError, blockManifest bool) *core.RefusalError {
	t.Helper()
	dir := t.TempDir()
	if blockManifest {
		if err := os.Mkdir(filepath.Join(dir, "launcher.json"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	c := &coordinator{
		st: &state{req: &core.RunRequest{}}, dir: dir,
		record: jq.NewObj("schema_version", "2"), binding: jq.NewObj(), failures: []any{},
	}
	return c.recordCross([]crossOutcome{{ref: outcomeRef}})
}

func TestRecordCrossPersistRefusalWinsOverOutcome(t *testing.T) {
	t.Parallel()
	outcomeRef := &core.RefusalError{Code: "outcome-refused", Message: "the cross outcome broke"}
	t.Run("persist failure is the refusal", func(t *testing.T) {
		t.Parallel()
		ref := recordCrossOutcome(t, outcomeRef, true)
		if ref == nil || ref.Code != "agent-record-failed" ||
			ref.Message != "cannot write execution artifact: launcher.json" {
			t.Fatalf("recordCross refusal = %v, want the persist failure", ref)
		}
	})
	t.Run("persist success keeps the outcome refusal", func(t *testing.T) {
		t.Parallel()
		if ref := recordCrossOutcome(t, outcomeRef, false); ref != outcomeRef {
			t.Fatalf("recordCross refusal = %v, want the outcome refusal %v", ref, outcomeRef)
		}
	})
}

// SimulatesProcesses marks a test double: it starts no host process,
// so no review launch through it is OS-sandboxed.
func (*phaseCommander) SimulatesProcesses() bool { return true }

// Two finders bind every result to what the bundle reviewed. A bundle that
// names neither a head nor an uncommitted state has nothing to bind to, and
// that has to come out before an agent is paid for, not after.
func TestTwoFindersRefuseANamelessBundleBeforeLaunch(t *testing.T) {
	t.Parallel()
	req, commander := coordinatorFixture(t)
	req.FindersRaw = "2"
	writeUnder(t, commander.dir, "PR.json", `{"number":42,"state":"OPEN"}`)
	_, ref := Run(t.Context(), req)
	want := "the bundle names neither a head commit nor the uncommitted state it holds, " +
		"so the results of two finders cannot be bound to it"
	if ref == nil || ref.Code != "missing-bundle" || ref.Message != want {
		t.Fatalf("refusal = %v, want missing-bundle %q", ref, want)
	}
	if launched := commander.launched(); len(launched) != 0 {
		t.Fatalf("launched %q for a run that cannot succeed", launched)
	}
	if _, err := os.Stat(filepath.Join(commander.dir, "x-finder-1")); !os.IsNotExist(err) {
		t.Errorf("the refusal left a phase directory: %v", err)
	}
}

// Beside another reviewer only the message of a refusal is shown, so what is
// wrong with the answer has to stand in it.
func TestCauseLinesNameWhatIsWrongWithAnAnswer(t *testing.T) {
	t.Parallel()
	problem := core.Problem{Level: core.ProblemLevelError, Path: "$.findings[0].severity", Message: `unknown severity "blocker"`}
	c := &coordinator{
		failures: []any{jq.NewObj(keyPhase, "x-finder-1", "code", codeRepairExhausted)},
		causes: map[string]*core.RefusalError{"x-finder-1": {
			Code: codeRepairExhausted, Message: "1 error(s)", Problems: []core.Problem{problem, {Level: "warning", Path: "$.x", Message: "no error"}},
		}},
	}
	if got, want := c.causeLines(), `1 error(s) ($.findings[0].severity: unknown severity "blocker");`; !strings.Contains(got, want) {
		t.Errorf("causeLines = %q, want %q", got, want)
	}
	c.causes["x-finder-1"].ProblemsTruncated = 10
	if got, want := c.causeLines(), `"blocker"; 10 more problem(s) not listed);`; !strings.Contains(got, want) {
		t.Errorf("causeLines = %q, want %q", got, want)
	}
}
