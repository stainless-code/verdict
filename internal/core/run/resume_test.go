package run

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
)

func resumeFixture(t *testing.T, slug string) (*core.RunRequest, *phaseCommander) {
	t.Helper()
	req, commander := coordinatorFixture(t)
	req.FindersRaw = ""
	dir := filepath.Join(filepath.Dir(commander.dir), slug)
	if err := os.Rename(commander.dir, dir); err != nil {
		t.Fatal(err)
	}
	commander.dir = dir
	if err := os.Remove(filepath.Join(dir, "PR.json")); err != nil {
		t.Fatal(err)
	}
	req.Pr = slug
	const headSHA, baseSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	writeUnder(t, dir, "source.json", `{"kind":"range","ends_at":"elsewhere","head_sha":"`+headSHA+`","base_sha":"`+baseSHA+`"}`)
	root := req.RepoRoot
	req.Root = &root
	snap, ref := controls.Resolve(t.Context(), nil, &controls.Request{
		BundleDir: dir, Root: root, BaseSHA: baseSHA, AllowHead: true,
	})
	if ref != nil {
		t.Fatalf("resolve controls: %v", ref)
	}
	capture, _, err := config.ReadRunState(dir)
	if err != nil {
		t.Fatal(err)
	}
	capture.BaseSHA = baseSHA
	capture.Inventory = config.InventoryHashes(snap)
	if err := config.WriteRunState(dir, capture); err != nil {
		t.Fatal(err)
	}
	return req, commander
}

func interruptRun(t *testing.T, req *core.RunRequest, commander *phaseCommander, phase string) {
	t.Helper()
	commander.failPhase = phase
	if _, ref := Run(t.Context(), req); ref == nil {
		t.Fatalf("%s was expected to interrupt the run", phase)
	}
	commander.failPhase = ""
	commander.reset()
}

func resumeManifest(t *testing.T, dir string) *jq.Obj {
	t.Helper()
	return readPhaseObject(t, filepath.Join(dir, "launcher.json"))
}

func resumeBlock(t *testing.T, manifest *jq.Obj) *jq.Obj {
	t.Helper()
	block, ok := readcommon.FieldOf(manifest, "resume").(*jq.Obj)
	if !ok {
		t.Fatalf("manifest carries no resume block: %s", jq.Compact(manifest))
	}
	return block
}

func phaseList(t *testing.T, block *jq.Obj, key string) []string {
	t.Helper()
	out := []string{}
	for _, row := range jq.Elements(readcommon.FieldOf(block, key)) {
		out = append(out, jq.StrOf(row))
	}
	return out
}

func TestResumeRerunsOnlyTheFailedFinder(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-finder")
	interruptRun(t, req, commander, "x-finder-2")

	req.Resume = true
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("resume refused: %v launches=%v", ref, commander.launched())
	}
	assertFinderResume(t, response, commander)
	assertResumedBundleRecords(t, req)
}

func assertFinderResume(t *testing.T, response *core.RunResponse, commander *phaseCommander) {
	t.Helper()
	assertPhaseGroups(t, commander.launched(), []string{"x-finder-2"}, []string{"x-cross-1", "x-cross-2"})
	if calls := commander.phaseCalls("x-finder-1"); calls != 0 {
		t.Fatalf("finder-1 launched %d times; a completed finder must never be re-invoked", calls)
	}
	resumed := response.Data.Resume
	if resumed == nil {
		t.Fatal("resumed run carried no resume provenance")
	}
	if resumed.PriorStatus != "partial" || resumed.Attempts != 2 ||
		resumed.Fingerprint == "" || resumed.PromptsHash == "" {
		t.Fatalf("resume provenance = %+v", resumed)
	}
	if want := []string{"x-finder-1"}; !slices.Equal(resumed.Reused, want) {
		t.Fatalf("reused = %v, want %v", resumed.Reused, want)
	}
	if want := []string{"x-finder-2", "union", "x-cross-1", "x-cross-2"}; !slices.Equal(resumed.Executed, want) {
		t.Fatalf("executed = %v, want %v", resumed.Executed, want)
	}
	assertRecordedResume(t, commander.dir, resumed.Reused, resumed.Executed)
}

func assertRecordedResume(t *testing.T, dir string, reused, executed []string) {
	t.Helper()
	block := resumeBlock(t, resumeManifest(t, dir))
	if got := phaseList(t, block, "reused"); !slices.Equal(got, reused) {
		t.Fatalf("recorded reused = %v, want %v", got, reused)
	}
	if got := phaseList(t, block, "executed"); !slices.Equal(got, executed) {
		t.Fatalf("recorded executed = %v, want %v", got, executed)
	}
	if got := jq.StrOf(readcommon.FieldOf(block, "prior_status")); got != "partial" {
		t.Fatalf("recorded prior_status = %q", got)
	}
}

func assertResumedBundleRecords(t *testing.T, req *core.RunRequest) {
	t.Helper()
	if _, ref := recordcore.Run(t.Context(), &recordcore.Request{
		ReadRequest: req.ReadRequest, Effective: core.Defaults(),
	}); ref != nil {
		t.Fatalf("record refused the resumed bundle: %v", ref)
	}
	assertResumedGates(t, req)
}

func assertResumedGates(t *testing.T, req *core.RunRequest) {
	t.Helper()
	critical := runResumedGate(t, req, "critical")
	if critical.Gate == nil || !critical.Gate.Passed {
		t.Fatalf("gate at critical failed on the resumed bundle: %+v", critical.Gate)
	}
	important := runResumedGate(t, req, "important")
	if important.Gate == nil {
		t.Fatalf("gate at important returned no gate: %+v", important.Data)
	}
	if detail := gateDetail(important.Gate, "findings"); !strings.Contains(detail, "1 open finding") {
		t.Fatalf("findings dimension = %q, want the recorded finding", detail)
	}
	if !important.GateFailed {
		t.Fatal("gate at important passed a review that records an open important finding")
	}
	if important.Data.Approval == nil || important.Data.Approval.Insufficient || len(important.Data.Approval.GatingSigs) != 1 {
		t.Fatalf("report approval on the resumed bundle = %+v", important.Data.Approval)
	}
}

func runResumedGate(t *testing.T, req *core.RunRequest, check string) *reportcore.Response {
	t.Helper()
	response, ref := reportcore.Run(t.Context(), &reportcore.Request{
		ReadRequest: req.ReadRequest, Effective: core.Defaults(),
		Flags: reportcore.Flags{Check: check, Coverage: "warn"},
	})
	if ref != nil {
		t.Fatalf("gate at %s refused the resumed bundle: %v", check, ref)
	}
	return response
}

func gateDetail(gate *core.ReportGate, id string) string {
	for _, dimension := range gate.Dimensions {
		if dimension.ID == id {
			return dimension.Detail
		}
	}
	return ""
}

func TestResumeReusesCompletedCrossChecks(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-cross")
	interruptRun(t, req, commander, "x-cross-2")

	req.Resume = true
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("resume refused: %v launches=%v", ref, commander.launched())
	}
	assertPhaseGroups(t, commander.launched(), []string{"x-cross-2"})
	if want := []string{"x-finder-1", "x-finder-2", "x-cross-1"}; !slices.Equal(response.Data.Resume.Reused, want) {
		t.Fatalf("reused = %v, want %v", response.Data.Resume.Reused, want)
	}
	if want := []string{"union", "x-cross-2"}; !slices.Equal(response.Data.Resume.Executed, want) {
		t.Fatalf("executed = %v, want %v", response.Data.Resume.Executed, want)
	}
}

func TestResumeOfCompleteExecutionIsIdempotent(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-complete")
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("first run refused: %v", ref)
	}
	commander.reset()

	req.Resume = true
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("resume refused: %v launches=%v", ref, commander.launched())
	}
	if launched := commander.launched(); len(launched) != 0 {
		t.Fatalf("re-running a complete execution launched %v", launched)
	}
	resume := response.Data.Resume
	if resume.PriorStatus != "complete" || resume.Attempts != 2 {
		t.Fatalf("resume provenance = %+v", resume)
	}
	if want := []string{"x-finder-1", "x-finder-2", "x-cross-1", "x-cross-2"}; !slices.Equal(resume.Reused, want) {
		t.Fatalf("reused = %v, want %v", resume.Reused, want)
	}
	if want := []string{"union"}; !slices.Equal(resume.Executed, want) {
		t.Fatalf("executed = %v, want %v", resume.Executed, want)
	}
}

func TestResumeRefusesDriftedInputs(t *testing.T) {
	t.Parallel()
	cases := []resumeDriftCase{
		{
			name: "mutated full.diff", adjust: mutateFixtureDiff,
			code: codeResumeDrift, want: "full.diff changed",
		},
		{
			name: "mutated run.json", adjust: mutateFixtureRunState,
			code: codeResumeDrift, want: runStateFile + " changed",
		},
		{
			name: "changed prompts_hash", adjust: mutateFixturePromptsHash,
			code: codeResumeDrift, want: "prompts_hash changed",
		},
		{
			name: "changed recorded agent", adjust: mutateFixtureAgent,
			code: codeResumeDrift, want: "the agent differs from the interrupted run's",
		},
		{
			name: "changed controls seal", adjust: mutateFixtureConfigSeal,
			code: "controls-stale", want: "captured inputs changed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assertResumeDrift(t, tc) })
	}
}

type resumeDriftCase struct {
	adjust func(t *testing.T, dir string)
	name   string
	code   string
	want   string
}

func assertResumeDrift(t *testing.T, tc resumeDriftCase) {
	t.Helper()
	req, commander := resumeFixture(t, "local-resume-drift")
	interruptRun(t, req, commander, "x-finder-2")
	tc.adjust(t, commander.dir)
	req.Resume = true
	_, ref := Run(t.Context(), req)
	if ref == nil {
		t.Fatalf("%s: drifted bundle resumed", tc.name)
	}
	if ref.Code != tc.code {
		t.Fatalf("refusal code = %q, want %q (%s)", ref.Code, tc.code, ref.Message)
	}
	if !strings.Contains(ref.Message, tc.want) {
		t.Fatalf("refusal message %q does not name %q", ref.Message, tc.want)
	}
	if launched := commander.launched(); len(launched) != 0 {
		t.Fatalf("drifted bundle launched %v", launched)
	}
}

func mutateFixtureDiff(t *testing.T, dir string) {
	t.Helper()
	writeUnder(t, dir, "full.diff", fixtureDiff+"\n")
}

func mutateFixtureRunState(t *testing.T, dir string) {
	t.Helper()
	mutateRunStateField(t, dir, `"captured_at": ""`, `"captured_at": "2020-01-01T00:00:00Z"`)
}

func mutateFixturePromptsHash(t *testing.T, dir string) {
	t.Helper()
	mutateResumeField(t, dir, "prompts_hash", strings.Repeat("0", 64))
}

func mutateFixtureAgent(t *testing.T, dir string) {
	t.Helper()
	mutateResumeField(t, dir, "agent", "other-agent")
}

func mutateFixtureConfigSeal(t *testing.T, dir string) {
	t.Helper()
	mutateRunStateField(t, dir, `"config_sha256": ""`, `"config_sha256": "deadbeef"`)
}

func mutateRunStateField(t *testing.T, dir, old, replacement string) {
	t.Helper()
	path := filepath.Join(dir, runStateFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), old) {
		t.Fatalf("%s does not carry %q", path, old)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), old, replacement, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mutateResumeField(t *testing.T, dir, key, value string) {
	t.Helper()
	path := filepath.Join(dir, launcherFile)
	manifest := resumeManifest(t, dir)
	block := resumeBlock(t, manifest)
	block.Set(key, value)
	if err := os.WriteFile(path, []byte(jq.PrettyOrdered(manifest)), 0o644); err != nil {
		t.Fatal(err)
	}
}

type resumeDamageCase struct {
	damage func(t *testing.T, path string)
	name   string
	want   string
}

func TestResumeRefusesDamagedBoundArtifact(t *testing.T) {
	t.Parallel()
	cases := []resumeDamageCase{
		{damage: removeBoundReview, name: "missing", want: "is missing"},
		{damage: corruptBoundReview, name: "corrupt", want: "changed since the interrupted execution"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assertDamagedArtifactRefusal(t, tc) })
	}
}

func assertDamagedArtifactRefusal(t *testing.T, tc resumeDamageCase) {
	t.Helper()
	req, commander := resumeFixture(t, "local-resume-damaged")
	interruptRun(t, req, commander, "x-finder-2")
	tc.damage(t, filepath.Join(commander.dir, "x-finder-1", reviewFile))
	req.Resume = true
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != codeResumeDrift {
		t.Fatalf("refusal = %v", ref)
	}
	if !strings.Contains(ref.Message, tc.want) {
		t.Fatalf("refusal message %q does not name %q", ref.Message, tc.want)
	}
	if launched := commander.launched(); len(launched) != 0 {
		t.Fatalf("damaged artifact launched %v", launched)
	}
}

func removeBoundReview(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func corruptBoundReview(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(`{"schema_version":"1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResumeWithoutPriorExecutionRefuses(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-fresh")
	req.Resume = true
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != codeCannotResume {
		t.Fatalf("refusal = %v", ref)
	}
	if !strings.Contains(ref.Message, "no launcher record") {
		t.Fatalf("refusal message = %q", ref.Message)
	}
	if launched := commander.launched(); len(launched) != 0 {
		t.Fatalf("refusal launched %v", launched)
	}
}

func TestResumeRefusesOneFinderShape(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-single")
	req.Resume = true
	req.FindersRaw = "1"
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != codeCannotResume {
		t.Fatalf("refusal = %v", ref)
	}
	if launched := commander.launched(); len(launched) != 0 {
		t.Fatalf("one-finder resume launched %v", launched)
	}
}

func TestResumeRefusesRenderShapes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		apply func(*core.RunRequest)
		name  string
	}{
		{apply: renderPrint, name: "print"},
		{apply: renderStage, name: "stage"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assertRenderResumeRefusal(t, tc.apply) })
	}
}

func assertRenderResumeRefusal(t *testing.T, apply func(*core.RunRequest)) {
	t.Helper()
	req, commander := resumeFixture(t, "local-resume-render")
	interruptRun(t, req, commander, "x-finder-2")
	req.Resume = true
	apply(req)
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != codeBadFlags {
		t.Fatalf("refusal = %v", ref)
	}
	if launched := commander.launched(); len(launched) != 0 {
		t.Fatalf("render resume launched %v", launched)
	}
}

func renderPrint(req *core.RunRequest) { req.Print = true }

func renderStage(req *core.RunRequest) { req.StageRaw = "1" }

func readFixtureFile(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func assertFileUntouched(t *testing.T, path string, before []byte) {
	t.Helper()
	if after := readFixtureFile(t, path); !bytes.Equal(after, before) {
		t.Fatalf("%s changed under a refusal:\nbefore: %s\nafter:  %s", path, before, after)
	}
}

func executionIDOf(t *testing.T, dir string) string {
	t.Helper()
	captured, _, err := config.ReadRunState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if captured == nil || captured.Execution == nil {
		t.Fatalf("%s carries no execution reference", runStateFile)
	}
	return captured.Execution.ID
}

func assertResumeRefused(t *testing.T, req *core.RunRequest, commander *phaseCommander, path string,
	before []byte, code, want string,
) {
	t.Helper()
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != code {
		t.Fatalf("resume refusal = %v, want %s", ref, code)
	}
	if want != "" && !strings.Contains(ref.Message, want) {
		t.Fatalf("refusal message %q does not name %q", ref.Message, want)
	}
	if launched := commander.launched(); len(launched) != 0 {
		t.Fatalf("refused resume launched %v", launched)
	}
	assertFileUntouched(t, path, before)
}

func TestResumeSpendRefusalLeavesTheRecordUntouched(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-spend")
	interruptRun(t, req, commander, "x-finder-2")
	path := filepath.Join(commander.dir, launcherFile)
	before := readFixtureFile(t, path)
	req.SpendPlan = []spend.Phase{{
		ExecutionID: executionIDOf(t, commander.dir), LaunchID: "finder-1-discovery-1",
		Finder: "finder-1", Phase: "discovery", USD: new(2.0),
	}}
	req.Env["REVIEW_BUDGET_USD"] = "1"
	req.Resume = true
	assertResumeRefused(t, req, commander, path, before, "budget-exceeded", "")
}

func TestResumeRefusesDamagedBoundCrossCheck(t *testing.T) {
	t.Parallel()
	cases := []resumeDamageCase{
		{damage: removeBoundReview, name: "missing", want: "is missing"},
		{damage: corruptBoundReview, name: "corrupt", want: "changed since the interrupted execution"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assertDamagedCrossRefusal(t, tc) })
	}
}

func assertDamagedCrossRefusal(t *testing.T, tc resumeDamageCase) {
	t.Helper()
	req, commander := resumeFixture(t, "local-resume-cross-damaged")
	interruptRun(t, req, commander, "x-cross-2")
	path := filepath.Join(commander.dir, launcherFile)
	before := readFixtureFile(t, path)
	tc.damage(t, filepath.Join(commander.dir, "x-cross-1", "verdicts.json"))
	req.Resume = true
	assertResumeRefused(t, req, commander, path, before, codeResumeDrift, tc.want)
	assertResumeRefused(t, req, commander, path, before, codeResumeDrift, tc.want)
}

func TestResumeContinuesAcrossInterruptedAttempts(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-chain")
	interruptRun(t, req, commander, "x-finder-2")
	assertResumeAttempt(t, commander.dir, resumeAttempt{
		attempts: 1, bound: "x-finder-1/review.json",
		failed: "x-finder-2", status: "partial",
	})
	assertChainSecondAttempt(t, req, commander)
	commander.reset()

	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("third attempt refused: %v launches=%v", ref, commander.launched())
	}
	assertChainThirdAttempt(t, response, commander)
}

func assertChainSecondAttempt(t *testing.T, req *core.RunRequest, commander *phaseCommander) {
	t.Helper()
	req.Resume = true
	commander.failPhase = "x-cross-1"
	if _, ref := Run(t.Context(), req); ref == nil {
		t.Fatal("second attempt was expected to interrupt on x-cross-1")
	}
	commander.failPhase = ""
	assertResumeAttempt(t, commander.dir, resumeAttempt{
		attempts: 2, bound: "x-finder-2/review.json",
		failed: "x-cross-1", status: "partial",
	})
	assertPhaseGroups(t, commander.launched(),
		[]string{"x-finder-2"}, []string{"x-cross-1", "x-cross-2"})
}

func assertChainThirdAttempt(t *testing.T, response *core.RunResponse, commander *phaseCommander) {
	t.Helper()
	assertPhaseGroups(t, commander.launched(), []string{"x-cross-1"})
	resume := response.Data.Resume
	if resume.Attempts != 3 || resume.PriorStatus != "partial" {
		t.Fatalf("resume provenance = %+v", resume)
	}
	if want := []string{"x-finder-1", "x-finder-2", "x-cross-2"}; !slices.Equal(resume.Reused, want) {
		t.Fatalf("reused = %v, want %v", resume.Reused, want)
	}
	if want := []string{"union", "x-cross-1"}; !slices.Equal(resume.Executed, want) {
		t.Fatalf("executed = %v, want %v", resume.Executed, want)
	}
	manifest := resumeManifest(t, commander.dir)
	if got := jq.StrOf(readcommon.FieldOf(manifest, keyStatus)); got != "complete" {
		t.Fatalf("status = %q, want complete", got)
	}
	if failures := jq.Elements(readcommon.FieldOf(manifest, keyFailures)); len(failures) != 0 {
		t.Fatalf("failures = %v, want none", failures)
	}
}

type resumeAttempt struct {
	bound    string
	failed   string
	status   string
	attempts int
}

func assertResumeAttempt(t *testing.T, dir string, want resumeAttempt) {
	t.Helper()
	manifest := resumeManifest(t, dir)
	if got := jq.StrOf(readcommon.FieldOf(manifest, "status")); got != want.status {
		t.Fatalf("attempt %d status = %q, want %q", want.attempts, got, want.status)
	}
	block := resumeBlock(t, manifest)
	if got := int(readcommon.NumOr(readcommon.FieldOf(block, "attempts"))); got != want.attempts {
		t.Fatalf("attempts = %d, want %d", got, want.attempts)
	}
	if digest := boundDigest(manifest, want.bound); digest == "" {
		t.Fatalf("attempt %d bound no digest for %s: %s", want.attempts, want.bound, jq.Compact(manifest))
	}
	if rows := jq.Elements(readcommon.FieldOf(manifest, "failures")); len(rows) != 1 ||
		jq.StrOf(readcommon.FieldOf(rows[0], "phase")) != want.failed {
		t.Fatalf("attempt %d failures = %v, want %s", want.attempts, rows, want.failed)
	}
}

func TestResumeInProgressRunKeepsItsFinders(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-killed")
	killAttempt(t, req, commander, "x-cross-1")
	assertInProgressBindings(t, commander.dir, 1)

	req.Resume = true
	killAttempt(t, req, commander, "x-cross-2")
	assertPhaseGroups(t, commander.launched(), []string{"x-cross-1", "x-cross-2"})
	assertInProgressBindings(t, commander.dir, 2)

	commander.reset()
	commander.cancelOn = ""
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("resume refused: %v launches=%v", ref, commander.launched())
	}
	assertPhaseGroups(t, commander.launched(), []string{"x-cross-1", "x-cross-2"})
	if response.Data.Resume.PriorStatus != statusInProgress || response.Data.Resume.Attempts != 3 {
		t.Fatalf("resume provenance = %+v", response.Data.Resume)
	}
	if want := []string{"x-finder-1", "x-finder-2"}; !slices.Equal(response.Data.Resume.Reused, want) {
		t.Fatalf("reused = %v, want %v", response.Data.Resume.Reused, want)
	}
}

func killAttempt(t *testing.T, req *core.RunRequest, commander *phaseCommander, phase string) {
	t.Helper()
	commander.reset()
	ctx, cancel := context.WithCancel(t.Context())
	commander.cancel, commander.cancelOn = cancel, phase
	if _, ref := Run(ctx, req); ref == nil || ref.Code != codeCanceled {
		t.Fatalf("attempt killed on %s refused with %v", phase, ref)
	}
}

func TestCanceledExecutionIsResumable(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-canceled")
	ctx, cancel := context.WithCancel(t.Context())
	commander.cancel, commander.cancelOn = cancel, "x-finder-2"
	response, ref := Run(ctx, req)
	if ref == nil || ref.Code != codeCanceled {
		t.Fatalf("canceled attempt refusal = %v", ref)
	}
	if response == nil || !response.Resumable {
		t.Fatalf("response = %+v, want resumable", response)
	}
}

func TestAggregateReplansBeforeOfferingResume(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-offer-drift")
	interruptRun(t, req, commander, "x-cross-1")
	writeUnder(t, commander.dir, "context.txt", "moved\n")
	c := crossFailedCoordinator(t, req, commander)
	ref := c.validateAggregate()
	if ref == nil || ref.Code != "review-insufficient" || c.resumable || !ref.ResumeBlocked {
		t.Fatalf("aggregate = %+v resumable %v, want a blocked resume", ref, c.resumable)
	}
	if !strings.Contains(ref.Message, "context.txt changed") ||
		!strings.Contains(ref.Message, "re-run without --resume") ||
		strings.Contains(ref.Message, "continue it with --resume") {
		t.Errorf("message = %q, want the moved input named with a fresh run", ref.Message)
	}
}

func crossFailedCoordinator(t *testing.T, req *core.RunRequest, commander *phaseCommander) *coordinator {
	t.Helper()
	st := &state{req: req, twoFinders: true}
	def, ref := st.agent()
	if ref != nil {
		t.Fatal(ref)
	}
	timeout, ref := st.timeout()
	if ref != nil {
		t.Fatal(ref)
	}
	args, ref := st.argsFor(&def, commander.dir, timeout)
	if ref != nil {
		t.Fatal(ref)
	}
	return &coordinator{
		st: st, base: args, dir: commander.dir,
		failures: []any{jq.NewObj(keyPhase, "x-cross-1", "code", "cross-incomplete")},
		reviews:  make([]*jq.Obj, finderCount),
	}
}

func TestAggregateAsksForAnUnreadableReceiptBack(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-offer-receipt")
	interruptRun(t, req, commander, "x-cross-1")
	breakReceipt(t, commander.dir, "{")
	c := crossFailedCoordinator(t, req, commander)
	ref := c.validateAggregate()
	if ref == nil || c.resumable || ref.ResumeBlocked || ref.RestoreInput != "provenance.json cannot be read" {
		t.Fatalf("aggregate = %+v resumable %v, want a wait on the receipt", ref, c.resumable)
	}
	if !strings.Contains(ref.Message, "provenance.json cannot be read") ||
		strings.Contains(ref.Message, "without --resume") {
		t.Errorf("message = %q, want the receipt named and no fresh run", ref.Message)
	}
}

func TestCanceledExecutionWithDriftCannotResume(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-canceled-drift")
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	commander.cancelOn = "x-cross-1"
	var driftErr error
	commander.cancel = func() {
		driftErr = os.WriteFile(filepath.Join(commander.dir, "full.diff"), []byte(fixtureDiff+"\n"), 0o600)
		cancel()
	}
	response, ref := Run(ctx, req)
	if driftErr != nil {
		t.Fatal(driftErr)
	}
	if ref == nil || ref.Code != "canceled" {
		t.Fatalf("canceled attempt refusal = %v", ref)
	}
	if response == nil || response.Resumable {
		t.Fatalf("canceled execution with input drift: response present = %t, want present without a resume suggestion", response != nil)
	}
	if !ref.ResumeBlocked || !strings.Contains(ref.Message, "full.diff changed") {
		t.Errorf("cancellation refusal = %+v, want blocked resume with full.diff drift", ref)
	}
}

type cancelOnWarn struct {
	cancel context.CancelFunc
}

func (p *cancelOnWarn) Human(string) {}
func (p *cancelOnWarn) Diag(string)  {}
func (p *cancelOnWarn) Warn(string)  { p.cancel() }

func TestCanceledDiscoveryKeepsTheFinishedFinder(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-cancel-merge")
	commander.outputDir, commander.failPhase = true, "x-finder-2"
	ctx, cancel := context.WithCancel(t.Context())
	req.Progress = &cancelOnWarn{cancel: cancel}
	if _, ref := Run(ctx, req); ref == nil || ref.Code != codeCanceled {
		t.Fatalf("canceled attempt refusal = %v", ref)
	}
	manifest := resumeManifest(t, commander.dir)
	if boundDigest(manifest, "x-finder-1/review.json") == "" {
		t.Fatalf("canceled attempt bound no digest for the finished finder: %s", jq.Compact(manifest))
	}
	req.Progress = nil
	commander.outputDir, commander.failPhase = false, ""
	commander.reset()
	req.Resume = true
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("resume refusal = %v", ref)
	}
	if got := commander.phaseCalls("x-finder-1"); got != 0 {
		t.Fatalf("resume relaunched the finished finder %d time(s): %v", got, commander.launched())
	}
	if got := commander.phaseCalls("x-finder-2"); got != 1 {
		t.Fatalf("resume launched the failed finder %d time(s), want 1: %v", got, commander.launched())
	}
}

func assertInProgressBindings(t *testing.T, dir string, attempts int) {
	t.Helper()
	manifest := resumeManifest(t, dir)
	if got := jq.StrOf(readcommon.FieldOf(manifest, "status")); got != statusInProgress {
		t.Fatalf("killed attempt %d status = %q, want %q", attempts, got, statusInProgress)
	}
	block := resumeBlock(t, manifest)
	if got := int(readcommon.NumOr(readcommon.FieldOf(block, "attempts"))); got != attempts {
		t.Fatalf("killed attempt records attempts = %d, want %d", got, attempts)
	}
	for _, name := range []string{"x-finder-1/review.json", "x-finder-2/review.json"} {
		if boundDigest(manifest, name) == "" {
			t.Fatalf("killed attempt %d bound no digest for %s: %s", attempts, name, jq.Compact(manifest))
		}
	}
}

func TestResumeKilledMidFinderKeepsThePriorRecord(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-killed-finder")
	interruptRun(t, req, commander, "x-finder-2")
	req.Resume = true
	ctx, cancel := context.WithCancel(t.Context())
	commander.cancel, commander.cancelOn = cancel, "x-finder-2"
	if _, ref := Run(ctx, req); ref == nil || ref.Code != codeCanceled {
		t.Fatalf("killed attempt refusal = %v", ref)
	}
	manifest := resumeManifest(t, commander.dir)
	if digest := boundDigest(manifest, "x-finder-1/review.json"); digest == "" {
		t.Fatalf("killed attempt dropped finder-1's binding: %s", jq.Compact(manifest))
	}
	if digest := boundDigest(manifest, "x-finder-2/review.json"); digest != "" {
		t.Fatalf("killed attempt kept a binding for the finder it re-ran: %s", jq.Compact(manifest))
	}
	commander.reset()
	commander.cancelOn = ""

	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("resume refused: %v launches=%v", ref, commander.launched())
	}
	assertPhaseGroups(t, commander.launched(),
		[]string{"x-finder-2"}, []string{"x-cross-1", "x-cross-2"})
	if want := []string{"x-finder-1"}; !slices.Equal(response.Data.Resume.Reused, want) {
		t.Fatalf("reused = %v, want %v", response.Data.Resume.Reused, want)
	}
}

func TestResumeRefusesSymlinkedPhasePath(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"x-finder-1", "x-cross-2"} {
		t.Run(name, func(t *testing.T) { assertSymlinkedPhaseRefusal(t, name) })
	}
}

func assertSymlinkedPhaseRefusal(t *testing.T, name string) {
	t.Helper()
	req, commander := resumeFixture(t, "local-resume-link")
	interruptRun(t, req, commander, "x-finder-2")
	path := filepath.Join(commander.dir, launcherFile)
	before := readFixtureFile(t, path)
	outside := t.TempDir()
	target := filepath.Join(outside, name)
	if err := os.Rename(filepath.Join(commander.dir, name), target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(commander.dir, name)); err != nil {
		t.Fatal(err)
	}
	planted := readFixtureFile(t, filepath.Join(target, phaseFile(name)))

	req.Resume = true
	assertResumeRefused(t, req, commander, path, before, readcommon.CodeArtifactUnsafe, "is a symlink inside the bundle")
	if after := readFixtureFile(t, filepath.Join(target, phaseFile(name))); !bytes.Equal(after, planted) {
		t.Fatalf("resume wrote through the link into %s", target)
	}
}

func phaseFile(name string) string {
	if strings.HasPrefix(name, "x-cross-") {
		return "verdicts.json"
	}
	return reviewFile
}

func rewriteManifest(t *testing.T, dir string, mutate func(*jq.Obj)) {
	t.Helper()
	manifest := resumeManifest(t, dir)
	mutate(manifest)
	writeUnder(t, dir, launcherFile, jq.PrettyOrdered(manifest)+"\n")
}

func rebindArtifact(t *testing.T, dir, name string) {
	t.Helper()
	digest := shaHex(readFixtureFile(t, filepath.Join(dir, name)))
	rewriteManifest(t, dir, func(manifest *jq.Obj) {
		artifacts, ok := readcommon.FieldOf(manifest, "artifacts").(*jq.Obj)
		if !ok {
			t.Fatalf("manifest binds no artifacts: %s", jq.Compact(manifest))
		}
		artifacts.Set(portableKey(name), digest)
	})
}

func TestResumeRefusesRecoveredContextDrift(t *testing.T) {
	t.Parallel()
	cases := []struct {
		prepare func(t *testing.T, dir string)
		adjust  func(t *testing.T, dir string)
		name    string
	}{
		{
			name: "added",
			prepare: func(t *testing.T, _ string) {
				t.Helper()
			},
			adjust: func(t *testing.T, dir string) {
				t.Helper()
				writeUnder(t, dir, "context.txt", "a spec the interrupted run never read")
			},
		},
		{
			name: "removed",
			prepare: func(t *testing.T, dir string) {
				t.Helper()
				writeUnder(t, dir, "context.txt", "a spec the interrupted run read")
			},
			adjust: func(t *testing.T, dir string) {
				t.Helper()
				if err := os.Remove(filepath.Join(dir, "context.txt")); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, commander := resumeFixture(t, "local-resume-context")
			tc.prepare(t, commander.dir)
			interruptRun(t, req, commander, "x-finder-2")
			path := filepath.Join(commander.dir, launcherFile)
			before := readFixtureFile(t, path)
			tc.adjust(t, commander.dir)
			req.Resume = true
			assertResumeRefused(t, req, commander, path, before, codeResumeDrift, "context.txt changed")
		})
	}
}

func TestResumeRefusesChangedLaunchDefinition(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-launch-def")
	req.Agent = "local"
	optIn(req)
	defs := []config.PersonalAgent{{
		Name: "local", Binary: "local-agent", Args: []string{"exec"}, PromptFlag: "-t",
	}}
	interruptWith(t, req, commander, "x-finder-2", defs)
	path := filepath.Join(commander.dir, launcherFile)
	before := readFixtureFile(t, path)
	changed := []config.PersonalAgent{{
		Name: "local", Binary: "local-agent", Args: []string{"run"}, PromptFlag: "-t",
	}}
	req.Resume = true
	_, ref := WithAgents(t.Context(), req, changed)
	if ref == nil || ref.Code != codeResumeDrift {
		t.Fatalf("refusal = %v", ref)
	}
	if !strings.Contains(ref.Message, "launch definition") {
		t.Fatalf("refusal message = %q", ref.Message)
	}
	if launched := commander.launched(); len(launched) != 0 {
		t.Fatalf("changed definition launched %v", launched)
	}
	assertFileUntouched(t, path, before)
}

func TestLaunchDefDigestTracksEveryField(t *testing.T) {
	t.Parallel()
	base := agentcatalog.Launch{
		Binary: "agent", Args: []string{"exec"}, ProbeArgs: []string{"--version"},
		DiscoveryArgs: []string{"--exclude-tools", "bash"}, ReviewArgs: []string{"--setting-sources=user"},
	}
	restriction := []string{"--exclude-tools", "bash"}
	review := []string{"--setting-sources=user"}
	grant := []string{"--allowedTools=Edit(./.verdict/state/42/**/*.json)"}
	digest := launchDefDigest(&base, restriction, review, grant)
	if digest == "" || digest != launchDefDigest(&base, restriction, review, grant) {
		t.Fatalf("digest is not stable: %q", digest)
	}
	assertRowChangesMove(t, &base, digest, restriction, review, grant)
	for what, dropped := range map[string]string{
		"discovery restriction": launchDefDigest(&base, nil, review, grant),
		"review flags":          launchDefDigest(&base, restriction, nil, grant),
		"review write grant":    launchDefDigest(&base, restriction, review, nil),
	} {
		if dropped == digest {
			t.Errorf("digest ignored an attempt that dropped the %s", what)
		}
	}
	denied := base
	denied.Shell = agentcatalog.Shell{ConfigVar: "X_CONFIG", Config: "{}"}
	allowed := denied
	if ref := (&state{req: &core.RunRequest{AllowShell: true}}).settleShell(&allowed); ref != nil {
		t.Fatal(ref)
	}
	if launchDefDigest(&allowed, restriction, review, grant) == launchDefDigest(&denied, restriction, review, grant) {
		t.Error("digest ignored an --allow-shell attempt that dropped the settings denying the shell")
	}
}

func assertRowChangesMove(t *testing.T, base *agentcatalog.Launch, digest string, restriction, review, grant []string) {
	t.Helper()
	for _, change := range []func(*agentcatalog.Launch){
		func(def *agentcatalog.Launch) { def.Binary = "other-agent" },
		func(def *agentcatalog.Launch) { def.Args = []string{"run"} },
		func(def *agentcatalog.Launch) { def.ProbeArgs = nil },
		func(def *agentcatalog.Launch) { def.DiscoveryArgs = []string{"--exclude-tools", "bash,powershell"} },
		func(def *agentcatalog.Launch) { def.ReviewArgs = nil },
		func(def *agentcatalog.Launch) {
			def.Shell = agentcatalog.Shell{ConfigVar: "X_CONFIG", Config: "{}"}
		},
	} {
		changed := *base
		change(&changed)
		if launchDefDigest(&changed, restriction, review, grant) == digest {
			t.Errorf("digest ignored a launch definition change: %+v", changed)
		}
	}
}

func TestResumeDetectsReviewFlagsDrift(t *testing.T) {
	t.Parallel()
	const slug = "local-resume-review-flags"
	req, commander := resumeFixture(t, slug)
	interruptRun(t, req, commander, "x-finder-2")
	path := filepath.Join(commander.dir, launcherFile)
	def, _ := lookupAgent(nameClaude)
	restriction := discoveryRestriction(&def, false)
	grant := []string{"--allowedTools=Edit(./.verdict/state/" + slug + "/**/*.json)"}
	sealed := launchDefDigest(&def, restriction, reviewArgs(&def), grant)
	raw := readFixtureFile(t, path)
	if !strings.Contains(string(raw), sealed) {
		t.Fatalf("launcher.json does not carry the digest this test computes (%s)", sealed)
	}
	bare := def
	bare.ReviewArgs = nil
	writeUnder(t, commander.dir, launcherFile,
		strings.ReplaceAll(string(raw), sealed, launchDefDigest(&bare, restriction, nil, grant)))
	before := readFixtureFile(t, path)
	req.Resume = true
	assertResumeRefused(t, req, commander, path, before, codeResumeDrift, "launch definition")
}

func TestResumeDetectsDiscoveryRestrictionDrift(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-discovery")
	interruptRun(t, req, commander, "x-finder-2")
	path := filepath.Join(commander.dir, launcherFile)
	before := readFixtureFile(t, path)
	req.AllowShell = true
	req.Resume = true
	assertResumeRefused(t, req, commander, path, before, codeResumeDrift, "launch definition")
}

func interruptWith(t *testing.T, req *core.RunRequest, commander *phaseCommander, phase string,
	defs []config.PersonalAgent,
) {
	t.Helper()
	commander.failPhase = phase
	if _, ref := WithAgents(t.Context(), req, defs); ref == nil {
		t.Fatalf("%s was expected to interrupt the run", phase)
	}
	commander.failPhase = ""
	commander.reset()
}

func TestResumeRefusesInvalidRecordedAttempts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		value any
		name  string
	}{
		{name: "zero", value: 0},
		{name: "negative", value: -2},
		{name: "fractional", value: 1.5},
		{name: "string", value: "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertInvalidAttempts(t, tc.value)
		})
	}
}

func assertInvalidAttempts(t *testing.T, attempts any) {
	t.Helper()
	req, commander := resumeFixture(t, "local-resume-attempts")
	interruptRun(t, req, commander, "x-finder-2")
	rewriteManifest(t, commander.dir, func(manifest *jq.Obj) {
		resumeBlock(t, manifest).Set("attempts", attempts)
	})
	req.Resume = true
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != codeCannotResume || !strings.Contains(ref.Message, "at least one") {
		t.Fatalf("attempts %v refusal = %v", attempts, ref)
	}
	if launched := commander.launched(); len(launched) != 0 {
		t.Fatalf("attempts %v launched %v", attempts, launched)
	}
}

func TestResumeRefusesOversizedReads(t *testing.T) {
	t.Parallel()
	t.Run("record", func(t *testing.T) {
		req, commander := resumeFixture(t, "local-resume-big-record")
		interruptRun(t, req, commander, "x-finder-2")
		record := readFixtureFile(t, filepath.Join(commander.dir, launcherFile))
		writeUnder(t, commander.dir, launcherFile, string(record)+strings.Repeat(" ", int(maxResumeRecordBytes)))
		req.Resume = true
		_, ref := Run(t.Context(), req)
		if ref == nil || ref.Code != codeCannotResume {
			t.Fatalf("refusal = %v", ref)
		}
		if !strings.Contains(ref.Message, "record cap") {
			t.Fatalf("refusal message = %q", ref.Message)
		}
		if launched := commander.launched(); len(launched) != 0 {
			t.Fatalf("oversized record launched %v", launched)
		}
	})
	t.Run("artifact", func(t *testing.T) {
		req, commander := resumeFixture(t, "local-resume-big-artifact")
		interruptRun(t, req, commander, "x-finder-2")
		writeUnder(t, commander.dir, filepath.Join("x-finder-1", reviewFile),
			strings.Repeat("x", int(resumeArtifactCap)+1))
		rebindArtifact(t, commander.dir, filepath.Join("x-finder-1", reviewFile))
		path := filepath.Join(commander.dir, launcherFile)
		before := readFixtureFile(t, path)
		req.Resume = true
		assertResumeRefused(t, req, commander, path, before, codeResumeDrift, "read cap")
	})
}

func TestResumeComparesRecordedBudgetByValue(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-budget")
	req.BudgetRaw = "standard"
	interruptRun(t, req, commander, "x-finder-2")
	rewriteManifest(t, commander.dir, func(manifest *jq.Obj) {
		recorded, ok := readcommon.FieldOf(manifest, "budget").(*jq.Obj)
		if !ok {
			t.Fatalf("manifest records no budget: %s", jq.Compact(manifest))
		}
		reordered := jq.NewObj()
		for _, key := range slices.Backward(recorded.Keys) {
			value, _ := recorded.Get(key)
			reordered.Set(key, value)
		}
		manifest.Set("budget", reordered)
	})
	req.Resume = true
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("reordered budget refused: %v", ref)
	}

	req, commander = resumeFixture(t, "local-resume-budget-changed")
	req.BudgetRaw = "standard"
	interruptRun(t, req, commander, "x-finder-2")
	path := filepath.Join(commander.dir, launcherFile)
	before := readFixtureFile(t, path)
	req.BudgetRaw, req.Resume = "deep", true
	assertResumeRefused(t, req, commander, path, before, codeResumeDrift, "review budget differs")
}

func TestResumeKeepsSealedCrossCheckAcrossKills(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-cross-sealed")
	interruptRun(t, req, commander, "x-cross-2")
	if boundDigest(resumeManifest(t, commander.dir), "x-cross-1/verdicts.json") == "" {
		t.Fatal("interrupted attempt bound no digest for x-cross-1")
	}
	req.Resume = true
	killAttempt(t, req, commander, "x-cross-2")
	if boundDigest(resumeManifest(t, commander.dir), "x-cross-1/verdicts.json") == "" {
		t.Fatalf("killed attempt dropped the sealed cross check: %s",
			jq.Compact(resumeManifest(t, commander.dir)))
	}
	commander.reset()
	commander.cancelOn = ""
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("resume refused: %v launches=%v", ref, commander.launched())
	}
	assertPhaseGroups(t, commander.launched(), []string{"x-cross-2"})
	if want := []string{"x-finder-1", "x-finder-2", "x-cross-1"}; !slices.Equal(response.Data.Resume.Reused, want) {
		t.Fatalf("reused = %v, want %v", response.Data.Resume.Reused, want)
	}
}

func TestResumeSkipsSpendWhenNothingLaunches(t *testing.T) {
	t.Parallel()
	t.Run("complete", assertCompleteResumeSkipsSpend)
	t.Run("partial", assertPartialResumeAsksSpend)
}

func assertCompleteResumeSkipsSpend(t *testing.T) {
	t.Helper()
	req, commander := resumeFixture(t, "local-resume-spend-complete")
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("initial run refused: %v", ref)
	}
	commander.reset()
	tightBudget(t, req, commander.dir)
	req.Resume = true
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("completed resume refused: %v", ref)
	}
	if launched := commander.launched(); len(launched) != 0 {
		t.Fatalf("completed resume launched %v", launched)
	}
	if want := []string{"union"}; !slices.Equal(response.Data.Resume.Executed, want) {
		t.Fatalf("executed = %v, want %v", response.Data.Resume.Executed, want)
	}
}

func assertPartialResumeAsksSpend(t *testing.T) {
	t.Helper()
	req, commander := resumeFixture(t, "local-resume-spend-partial")
	interruptRun(t, req, commander, "x-finder-2")
	path := filepath.Join(commander.dir, launcherFile)
	before := readFixtureFile(t, path)
	tightBudget(t, req, commander.dir)
	req.Resume = true
	assertResumeRefused(t, req, commander, path, before, "budget-exceeded", "")
}

func tightBudget(t *testing.T, req *core.RunRequest, dir string) {
	t.Helper()
	req.SpendPlan = []spend.Phase{{
		ExecutionID: executionIDOf(t, dir), LaunchID: "finder-1-discovery-1",
		Finder: "finder-1", Phase: "discovery", USD: new(2.0),
	}}
	req.Env["REVIEW_BUDGET_USD"] = "1"
}

func TestResumeValidatesCrossRowsBeforePublishing(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-cross-rows")
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("initial run refused: %v", ref)
	}
	commander.reset()
	writeUnder(t, commander.dir, filepath.Join("x-cross-1", "verdicts.json"), `{"results":[]}`)
	rebindArtifact(t, commander.dir, filepath.Join("x-cross-1", "verdicts.json"))
	path := filepath.Join(commander.dir, launcherFile)
	before := readFixtureFile(t, path)
	planPath := filepath.Join(commander.dir, verificationDir, "plan.json")
	planBefore := readFixtureFile(t, planPath)
	req.Resume = true
	assertResumeRefused(t, req, commander, path, before, codeResumeDrift, "cross-check validation")
	assertFileUntouched(t, planPath, planBefore)
}

func TestResumeSealedBytesRejectsChangedArtifact(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-seal")
	interruptRun(t, req, commander, "x-finder-2")
	artifact := filepath.Join("x-finder-1", reviewFile)
	sealed := readFixtureFile(t, filepath.Join(commander.dir, artifact))
	state := &state{req: req}
	c := &coordinator{st: state, dir: commander.dir}
	if ref := c.sealedBytes(sealed, artifact); ref != nil {
		t.Fatalf("sealed bytes refused: %v", ref)
	}
	writeUnder(t, commander.dir, artifact, strings.Replace(string(sealed), "Changed value", "Changed codepath", 1))
	ref := c.sealedBytes(sealed, artifact)
	if ref == nil || ref.Code != codeResumeDrift || !strings.Contains(ref.Message, "after the resume verified it") {
		t.Fatalf("changed bytes refusal = %v", ref)
	}
}

func TestSnapshotArtifactKeysArePortable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeUnder(t, dir, filepath.Join("x-finder-1", reviewFile), "{}")
	snapshot := executionSnapshot{}
	if ref := snapshot.bindPhase(dir, "x-finder-1"); ref != nil {
		t.Fatal(ref)
	}
	if snapshot["x-finder-1/"+reviewFile] == "" {
		t.Fatalf("bound keys are not portable: %v", snapshot)
	}
	manifest := jq.NewObj("artifacts", jq.NewObj("x-finder-1/"+reviewFile, "abc"))
	if got := boundDigest(manifest, filepath.Join("x-finder-1", reviewFile)); got != "abc" {
		t.Fatalf("portable lookup = %q, want abc", got)
	}
	legacy := jq.NewObj("artifacts", jq.NewObj(`x-finder-1\`+reviewFile, "def"))
	if got := boundDigest(legacy, filepath.Join("x-finder-1", reviewFile)); got != "def" {
		t.Fatalf("legacy backslash lookup = %q, want def", got)
	}
}

func TestResumeRelaunchedFinderDoesNotReuseStaleReview(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-stale-finder")
	interruptRun(t, req, commander, "x-finder-2")
	stalePath := filepath.Join("x-finder-2", reviewFile)
	writeUnder(t, commander.dir, stalePath,
		`{"schema_version":"1","findings":[{"path":"a.go","line":2,"severity":"high","claim":"STALE-OLD-FINDING","quote":"value = 2","confidence":0.9}],"receipts":[{"path":"a.go","line":2,"quote":"value = 2"}]}`)
	rewriteManifest(t, commander.dir, func(manifest *jq.Obj) {
		if artifacts, ok := readcommon.FieldOf(manifest, "artifacts").(*jq.Obj); ok {
			artifacts.Delete("x-finder-2/" + reviewFile)
		}
	})
	commander.failPhase = "x-finder-2"
	req.Resume = true
	if _, ref := Run(t.Context(), req); ref == nil {
		t.Fatal("failed relaunched finder unexpectedly succeeded")
	}
	aggregate := string(readFixtureFile(t, filepath.Join(commander.dir, reviewFile)))
	if strings.Contains(aggregate, "STALE-OLD-FINDING") {
		t.Fatalf("relaunched failed finder contributed stale review to union: %s", aggregate)
	}
}

func TestResumeSeedSealedRejectsChangedCrossVerdicts(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-seed-sealed")
	interruptRun(t, req, commander, "x-cross-2")
	artifact := filepath.Join("x-cross-1", "verdicts.json")
	sealed := readFixtureFile(t, filepath.Join(commander.dir, artifact))
	c := &coordinator{
		st:       &state{req: req},
		dir:      commander.dir,
		snapshot: executionSnapshot{},
		resume: &resumePlan{
			reuseCross: []bool{true, false},
			crossBytes: [][]byte{sealed, nil},
		},
	}
	writeUnder(t, commander.dir, artifact, `{"results":[]}`)
	ref := c.seedSealed()
	if ref == nil || ref.Code != codeResumeDrift || !strings.Contains(ref.Message, "after the resume verified it") {
		t.Fatalf("seedSealed changed cross refusal = %v", ref)
	}
	if got := c.snapshot["x-cross-1/verdicts.json"]; got != "" {
		t.Fatalf("seedSealed bound mutated cross artifact: %q", got)
	}
}

func TestResumeDetectsThreadsFeedDrift(t *testing.T) {
	t.Parallel()
	t.Run("added", func(t *testing.T) {
		req, commander := resumeFixture(t, "local-resume-threads-added")
		interruptRun(t, req, commander, "x-finder-2")
		writeUnder(t, commander.dir, "threads.json", `{"schema_version":"1","threads":[]}`)
		path := filepath.Join(commander.dir, launcherFile)
		before := readFixtureFile(t, path)
		req.Resume = true
		assertResumeRefused(t, req, commander, path, before, codeResumeDrift, "threads.json")
	})
	t.Run("changed", func(t *testing.T) {
		req, commander := resumeFixture(t, "local-resume-threads-changed")
		writeUnder(t, commander.dir, "threads.json", `{"schema_version":"1","threads":[]}`)
		interruptRun(t, req, commander, "x-finder-2")
		writeUnder(t, commander.dir, "threads.json", `{"schema_version":"1","threads":[{"id":"t1"}]}`)
		path := filepath.Join(commander.dir, launcherFile)
		before := readFixtureFile(t, path)
		req.Resume = true
		assertResumeRefused(t, req, commander, path, before, codeResumeDrift, "threads.json")
	})
	t.Run("unchanged", func(t *testing.T) {
		req, commander := resumeFixture(t, "local-resume-threads-same")
		writeUnder(t, commander.dir, "threads.json", `{"schema_version":"1","threads":[]}`)
		interruptRun(t, req, commander, "x-finder-2")
		req.Resume = true
		response, ref := Run(t.Context(), req)
		if ref != nil {
			t.Fatalf("unchanged threads.json refused: %v", ref)
		}
		if want := []string{"x-finder-1"}; !slices.Equal(response.Data.Resume.Reused, want) {
			t.Fatalf("reused = %v, want %v", response.Data.Resume.Reused, want)
		}
	})
}

func TestResumeDetectsPassThroughDrift(t *testing.T) {
	t.Parallel()
	req, commander := resumeFixture(t, "local-resume-passthrough")
	req.PassThrough = []string{"--model", "alpha-secret-token"}
	interruptRun(t, req, commander, "x-finder-2")

	recordPath := filepath.Join(commander.dir, launcherFile)
	recordText := string(readFixtureFile(t, recordPath))
	if strings.Contains(recordText, "alpha-secret-token") {
		t.Fatalf("launcher.json leaked raw pass-through argument: %s", recordText)
	}

	before := readFixtureFile(t, recordPath)
	req.PassThrough = []string{"--model", "beta-other"}
	req.Resume = true
	assertResumeRefused(t, req, commander, recordPath, before, codeResumeDrift, "pass-through")

	req.PassThrough = []string{"--model", "alpha-secret-token"}
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("identical pass-through refused: %v", ref)
	}
	if want := []string{"x-finder-1"}; !slices.Equal(response.Data.Resume.Reused, want) {
		t.Fatalf("reused = %v, want %v", response.Data.Resume.Reused, want)
	}
}

func TestResumeRefusesAReceiptWithNoPromptsHash(t *testing.T) {
	t.Parallel()
	const unreadable = "provenance.json cannot be read"
	const noHash = "provenance.json records no prompts_hash"
	for _, tc := range []struct {
		name, slug, receipt, want string
	}{
		{name: "directory", slug: "local-receipt-dir", want: unreadable},
		{name: "not JSON", slug: "local-receipt-json", receipt: "{", want: unreadable},
		{name: "no prompts_hash", slug: "local-receipt-nohash", receipt: `{"schema_version":"1"}`, want: noHash},
		{name: "empty prompts_hash", slug: "local-receipt-empty", receipt: `{"prompts_hash":""}`, want: noHash},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertReceiptRefusal(t, tc.slug, tc.receipt, tc.want)
		})
	}
}

func assertReceiptRefusal(t *testing.T, slug, receipt, want string) {
	t.Helper()
	req, commander := resumeFixture(t, slug)
	interruptRun(t, req, commander, "x-cross-1")
	breakReceipt(t, commander.dir, receipt)
	path := filepath.Join(commander.dir, launcherFile)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	commander.reset()
	req.Resume = true
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != codeMissingBundle || !strings.Contains(ref.Message, want) {
		t.Fatalf("resume refusal = %v, want %s naming %q", ref, codeMissingBundle, want)
	}
	fix := "restore the input a resume reads (" + want + "), then re-run with --resume"
	if hint := core.VerbRefusalHint("run", ref); !strings.Contains(hint, fix) {
		t.Errorf("hint = %q, want %q", hint, fix)
	}
	if launched := commander.launched(); len(launched) != 0 {
		t.Errorf("refused resume launched %v", launched)
	}
	assertFileUntouched(t, path, before)
}

func breakReceipt(t *testing.T, dir, content string) {
	t.Helper()
	path := filepath.Join(dir, "provenance.json")
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if content != "" {
		writeUnder(t, dir, "provenance.json", content)
		return
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}
