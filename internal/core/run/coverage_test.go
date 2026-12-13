package run

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const coveredReviewDoc = `{"schema_version":"1","summary":"> ✅ no findings Reviewed the diff.","findings":[],` +
	`"receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new"}],"coverage":[{"file":"notes.txt","ranges":"all"}]}`

const msgNoCoverage = "coverage-incomplete: no coverage[] attestation in review.json on a non-chunked bundle"

func coverageRequest(root string, cmdr *sequenced, rounds string) *core.RunRequest {
	req := repairRequest(root, cmdr, rounds, &collector{})
	req.RequireCoverage = true
	return req
}

func TestRequireCoverageRepairsAMissingAttestation(t *testing.T) {
	t.Parallel()
	root := repairFixture(t)
	cmdr := perCall(t, root, repairReviewDoc, coveredReviewDoc)
	resp, ref := Run(t.Context(), coverageRequest(root, cmdr, "2"))
	requireRun(t, ref)
	assertSpawns(t, cmdr, 2)
	assertRepairProfile(t, resp, 2, 2, []bool{false, true})
	problems := resp.Data.Repair.Attempts[0].Problems
	if len(problems) != 1 || problems[0].Code != core.ProblemCodeCoverageIncomplete || problems[0].Path != "$.coverage" ||
		problems[0].Message != msgNoCoverage {
		t.Errorf("round-1 problems = %+v, want the one coverage-incomplete item carrying record's message", problems)
	}
	if !strings.Contains(lastPrompt(cmdr, 1), "\nThis run requires the coverage attestation the findings contract describes") {
		t.Errorf("round-1 directive does not state the requirement:\n%s", lastPrompt(cmdr, 1))
	}
	if !strings.Contains(lastPrompt(cmdr, 2), `"code":"coverage-incomplete"`) {
		t.Errorf("round-2 prompt does not name the coverage gap:\n%s", lastPrompt(cmdr, 2))
	}
}

func TestRequireCoverageCountsOmittedRangeErrors(t *testing.T) {
	t.Parallel()
	dir := bundleDir(repairFixture(t))
	review := []byte(`{"coverage":[` + strings.Repeat(`{"file":"notes.txt","ranges":["1-2"]},`, 59) +
		`{"file":"notes.txt","ranges":["1-2"]}]}`)
	check := withCoverage(dir, review, recordcore.CheckResult{})
	ref := recordcore.ReviewRefusal(check, false)
	if ref == nil || ref.Code != "bad-review-input" {
		t.Fatalf("refusal = %v, want bad-review-input", ref)
	}
	if len(ref.Problems) != 50 || ref.ProblemsTruncated != 10 {
		t.Errorf("listed %d, omitted %d; want 50 and 10", len(ref.Problems), ref.ProblemsTruncated)
	}
	if !strings.HasPrefix(ref.Message, "review.json has 60 problem(s)") {
		t.Errorf("message = %q, want it to count all 60 range errors", ref.Message)
	}
}

func TestWithCoverageAddsGateTruncatedAndOmitted(t *testing.T) {
	t.Parallel()
	dir := bundleDir(repairFixture(t))
	review := []byte(`{"coverage":[` + strings.Repeat(`{"file":"notes.txt","ranges":["1-2"]},`, 59) +
		`{"file":"notes.txt","ranges":["1-2"]}]}`)
	check := recordcore.CheckResult{
		Evidence:  &recordcore.EvidenceCheck{Errors: 3},
		Errors:    3,
		Truncated: 7,
		Problems: []core.Problem{{
			Path: "$.summary", Code: core.ProblemCodeBadEnum, Level: core.ProblemLevelWarning,
			Message: "one earlier warning",
		}},
	}
	got := withCoverage(dir, review, check)
	if got.Errors != 63 || got.Truncated != 18 || len(got.Problems) != 50 {
		t.Errorf("errors %d, truncated %d, listed %d; want 63, 18 (7 already truncated + 10 gate-omitted + 1 list-omitted) and 50",
			got.Errors, got.Truncated, len(got.Problems))
	}
}

func TestCoverageRefusalNeedsOnlyTheCoverageErrorAndNoEvidenceErrors(t *testing.T) {
	t.Parallel()
	coverageProblem := core.Problem{
		Path: "$.coverage", Code: core.ProblemCodeCoverageIncomplete, Level: core.ProblemLevelError,
		Message: "coverage gap: notes.txt unattested",
	}
	otherProblem := core.Problem{
		Path: "$.summary", Code: core.ProblemCodeBadEnum, Level: core.ProblemLevelError,
		Message: "summary is broken",
	}
	for name, tc := range map[string]struct {
		check      *recordcore.CheckResult
		wantCode   string
		wantSuffix string
	}{
		"zero evidence errors keeps the coverage refusal": {
			check: &recordcore.CheckResult{
				Evidence: &recordcore.EvidenceCheck{}, Errors: 1, Problems: []core.Problem{coverageProblem},
			},
			wantCode: "coverage-incomplete", wantSuffix: "coverage gap: notes.txt unattested",
		},
		"no evidence keeps the coverage refusal": {
			check: &recordcore.CheckResult{
				Errors: 1, Problems: []core.Problem{coverageProblem},
			},
			wantCode: "coverage-incomplete", wantSuffix: "coverage gap: notes.txt unattested",
		},
		"evidence errors suppress the coverage refusal": {
			check: &recordcore.CheckResult{
				Evidence: &recordcore.EvidenceCheck{Errors: 1}, Errors: 1, Problems: []core.Problem{coverageProblem},
			},
		},
		"a second error is not only coverage": {
			check: &recordcore.CheckResult{
				Errors: 2, Problems: []core.Problem{coverageProblem, otherProblem},
			},
		},
		"no problems": {check: &recordcore.CheckResult{Evidence: &recordcore.EvidenceCheck{}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkCoverageRefusal(t, tc.check, tc.wantCode, tc.wantSuffix)
		})
	}
}

func checkCoverageRefusal(t *testing.T, check *recordcore.CheckResult, wantCode, wantSuffix string) {
	t.Helper()
	ref := coverageRefusal(*check, "")
	if wantCode == "" {
		if ref != nil {
			t.Fatalf("refusal = %v, want none", ref)
		}
		return
	}
	if ref == nil || ref.Code != wantCode || !strings.HasSuffix(ref.Message, wantSuffix) {
		t.Fatalf("refusal = %v, want %s ending %q", ref, wantCode, wantSuffix)
	}
}

func TestCoverageIncompleteGapJoinsTheCappedList(t *testing.T) {
	t.Parallel()
	dir := bundleDir(repairFixture(t))
	check := withCoverage(dir, []byte(repairReviewDoc), cappedShapeCheck())
	if len(check.Problems) != core.ProblemCap {
		t.Errorf("listed %d problems, want %d", len(check.Problems), core.ProblemCap)
	}
	if check.Truncated != 1 || check.Errors != core.ProblemCap+1 {
		t.Errorf("truncated %d, errors %d; want 1 and %d", check.Truncated, check.Errors, core.ProblemCap+1)
	}
	assertCappedCoverageRefusal(t, recordcore.ReviewRefusal(check, false))
}

func cappedShapeCheck() recordcore.CheckResult {
	problems := make([]core.Problem, core.ProblemCap)
	for i := range problems {
		problems[i] = core.Problem{
			Path:    fmt.Sprintf("$.findings[%d].path", i),
			Code:    core.ProblemCodePathNotInDiff,
			Level:   core.ProblemLevelError,
			Message: `path "elsewhere.txt" is not in the fetched diff`,
		}
	}
	return recordcore.CheckResult{Problems: problems, Errors: core.ProblemCap}
}

func assertCappedCoverageRefusal(t *testing.T, ref *core.RefusalError) {
	t.Helper()
	if ref == nil || ref.Code != recordcore.CodeBadReviewInput {
		t.Fatalf("refusal = %v, want bad-review-input", ref)
	}
	if len(ref.Problems) != core.ProblemCap || ref.ProblemsTruncated != 1 {
		t.Errorf("refusal lists %d, truncated %d; want %d and 1", len(ref.Problems), ref.ProblemsTruncated, core.ProblemCap)
	}
	if !strings.HasPrefix(ref.Message, "review.json has 51 problem(s)") {
		t.Errorf("message = %q, want it to count all 51 problems", ref.Message)
	}
}

func TestWithoutRequireCoverageAnUnattestedReviewPasses(t *testing.T) {
	t.Parallel()
	root := repairFixture(t)
	cmdr := perCall(t, root, repairReviewDoc)
	_, ref := Run(t.Context(), repairRequest(root, cmdr, "2", &collector{}))
	requireRun(t, ref)
	assertSpawns(t, cmdr, 1)
	if strings.Contains(lastPrompt(cmdr, 1), "This run requires the coverage attestation") {
		t.Error("the directive states a coverage requirement nobody asked for")
	}
}

func TestRequireCoverageRefusesLikeRecord(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		rounds string
		want   string
		docs   []string
	}{
		{rounds: "1", docs: []string{repairReviewDoc}, want: msgNoCoverage},
		{
			rounds: "2", docs: []string{repairReviewDoc, repairReviewDoc},
			want: "repair stopped after round 2/2: review.json is byte-identical to round 1 (no progress): " + msgNoCoverage,
		},
	} {
		t.Run("rounds "+tc.rounds, func(t *testing.T) {
			t.Parallel()
			root := repairFixture(t)
			cmdr := perCall(t, root, tc.docs...)
			_, ref := Run(t.Context(), coverageRequest(root, cmdr, tc.rounds))
			if ref == nil || ref.Code != "coverage-incomplete" || ref.Message != tc.want {
				t.Fatalf("ref = %v, want coverage-incomplete: %s", ref, tc.want)
			}
		})
	}
}

const reviewGrantFlag = "--allowedTools=Edit(./.verdict/state/42/**/*.json)"

func TestRepairRoundsCarryTheScopedReviewGrant(t *testing.T) {
	t.Parallel()
	root := repairFixture(t)
	cmdr := perCall(t, root, invalidDoc, validDoc)
	_, ref := Run(t.Context(), repairRequest(root, cmdr, "2", &collector{}))
	requireRun(t, ref)
	assertSpawns(t, cmdr, 2)
	for _, argv := range cmdr.argv {
		if want := []string{"claude", "-p", discoveryFlag, settingsFlag, mcpFlag, modeFlag, modeDefault, reviewGrantFlag}; !slices.Equal(argv[:8], want) {
			t.Errorf("round argv = %q, want the prefix %q", argv[:len(argv)-1], want)
		}
	}
}

func TestFinderAndCrossLaunchesGrantOnlyTheirOwnDirectory(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, argv := range spawnedArgvs(t, "", false) {
		grants := grantsOf(argv)
		if len(grants) != 1 || !strings.HasPrefix(grants[0], "--allowedTools=Edit(./.verdict/state/42/") ||
			!strings.HasSuffix(grants[0], "/**/*.json)") {
			t.Fatalf("argv = %q, want one grant under the bundle", argv[:len(argv)-1])
		}
		seen[grants[0]] = true
	}
	if len(seen) != 4 {
		t.Errorf("grants = %v, want four distinct launch directories", seen)
	}
}

func TestOperatorToolFlagDropsTheReviewGrant(t *testing.T) {
	t.Parallel()
	for _, argv := range spawnedArgvs(t, "Read,Write", false) {
		if grants := grantsOf(argv); len(grants) != 0 {
			t.Errorf("argv = %q still carries verdict's grant %q", argv[:len(argv)-1], grants)
		}
	}
}

func grantsOf(argv []string) []string {
	var grants []string
	for _, arg := range argv[:len(argv)-1] {
		if strings.HasPrefix(arg, "--allowedTools=") {
			grants = append(grants, arg)
		}
	}
	return grants
}

func TestRulePath(t *testing.T) {
	t.Parallel()
	root := rulePathFixture(t)
	repo := filepath.Join(root, "repo")
	state := filepath.Join(repo, ".verdict", "state")
	bundle := filepath.Join(state, "42")
	checkout := filepath.Join(root, "checkout")
	for _, tc := range []struct {
		name, cwd, dir, want, why string
	}{
		{name: "inside cwd", cwd: repo, dir: bundle, want: "./.verdict/state/42"},
		{name: "dot-dot cleans to the bundle", cwd: repo, dir: filepath.Join(bundle, "..", "42"), want: "./.verdict/state/42"},
		{name: "the state root", cwd: repo, dir: state, why: "its directory resolves outside .verdict/state"},
		{name: "an ancestor", cwd: repo, dir: repo, why: "its directory resolves outside .verdict/state"},
		{name: "holds cwd", cwd: filepath.Join(bundle, "inner"), dir: bundle, why: "its directory holds the agent's working directory"},
		{name: "filesystem root", cwd: repo, dir: string(filepath.Separator), why: "its directory resolves outside .verdict/state"},
		{name: "missing", cwd: repo, dir: filepath.Join(state, "gone"), why: "its directory cannot be resolved"},
		{name: "space", cwd: repo, dir: filepath.Join(state, "a b"), why: rulePathSyntax},
		{name: "glob", cwd: repo, dir: filepath.Join(state, "x[1]"), why: rulePathSyntax},
		{name: "comma", cwd: repo, dir: filepath.Join(state, "a,b"), why: rulePathSyntax},
	} {
		if got, why := rulePath(tc.cwd, state, tc.dir); got != tc.want || why != tc.why {
			t.Errorf("%s: rulePath = %q, %q; want %q, %q", tc.name, got, why, tc.want, tc.why)
		}
	}
	assertOutsideCwdRulePath(t, checkout, state, bundle)
	assertSymlinkRulePath(t, root, repo, state)
	assertAbsoluteRulePaths(t)
}

func rulePathFixture(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "repo", ".verdict", "state")
	for _, dir := range []string{
		filepath.Join(state, "42", "inner"), filepath.Join(state, "a b"), filepath.Join(state, "x[1]"),
		filepath.Join(state, "a,b"), filepath.Join(root, "checkout"), filepath.Join(root, "outside"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func assertOutsideCwdRulePath(t *testing.T, checkout, state, bundle string) {
	t.Helper()
	got, why := rulePath(checkout, state, bundle)
	if spelled := absoluteRulePath(bundle); strings.Trim(spelled, rulePathSafe) != "" {
		if got != "" || why != rulePathSyntax {
			t.Errorf("outside cwd under an unsafe temp root: rulePath = %q, %q; want no grant, %q", got, why, rulePathSyntax)
		}
		return
	}
	if why != "" || !strings.HasPrefix(got, "//") || !strings.HasSuffix(got, "/repo/.verdict/state/42") {
		t.Errorf("outside cwd: rulePath = %q, %q; want the bundle's absolute // path", got, why)
	}
}

func assertSymlinkRulePath(t *testing.T, root, repo, state string) {
	t.Helper()
	link := filepath.Join(state, "link")
	if err := os.Symlink(filepath.Join(root, "outside"), link); err != nil {
		return
	}
	if got, why := rulePath(repo, state, link); got != "" || why != "its directory resolves outside .verdict/state" {
		t.Errorf("symlink: rulePath = %q, %q; want refused as outside the state root", got, why)
	}
}

const rulePathSyntax = "its path holds a character the permission-rule syntax reads as syntax"

func assertAbsoluteRulePaths(t *testing.T) {
	t.Helper()
	cases := map[string]string{"/": "", "/repo/x": "//repo/x", "/repo/.verdict/state/42": "//repo/.verdict/state/42"}
	if runtime.GOOS == "windows" {
		cases = map[string]string{
			`C:\`: "", `C:\repo\x`: "//c/repo/x", `C:\repo\.verdict\state\42`: "//c/repo/.verdict/state/42",
			`\\server\share\x`: "", `\\server\share`: "",
		}
	}
	for in, want := range cases {
		if got := absoluteRulePath(in); got != want {
			t.Errorf("absoluteRulePath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRequireCoverageKeepsTheEvidenceRefusal(t *testing.T) {
	t.Parallel()
	root := repairFixture(t)
	cmdr := perCall(t, root, unreceiptedDoc, unreceiptedDoc)
	_, ref := Run(t.Context(), coverageRequest(root, cmdr, "2"))
	if ref == nil || ref.Code != core.CodeReviewInsufficient {
		t.Fatalf("ref = %v, want review-insufficient", ref)
	}
}

const coverageContract = "Attest what you read — the default `gate` needs it: top-level `coverage[]` holds " +
	"`{\"file\":\"<path>\",\"ranges\":\"all\"}` per changed file, `[]` if none."

func TestFinderProcedureAsksForTheAttestation(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	dir := bundleDir(root)
	plain, ref := finderProcedure(dir, ".verdict/state/42", ".verdict/state/42/x-finder-1/review.json", 0)
	if ref != nil {
		t.Fatal(ref)
	}
	if !strings.Contains(string(plain), coverageContract) {
		t.Errorf("finder procedure never asks for coverage[]:\n%s", plain)
	}
	writeUnder(t, dir, filepath.Join("chunks", "manifest.json"), `{"chunks":[]}`)
	chunked, ref := finderProcedure(dir, ".verdict/state/42", ".verdict/state/42/x-finder-1/review.json", 0)
	if ref != nil {
		t.Fatal(ref)
	}
	if !strings.Contains(string(chunked), "Attest the chunks you read in top-level `chunks[]`, naming every manifest chunk") {
		t.Errorf("chunked finder procedure never asks for chunks[]:\n%s", chunked)
	}
}

func TestTwoFindersRequireCoverageRefusesAnUnattestedUnion(t *testing.T) {
	t.Parallel()
	req, phases := coordinatorFixture(t)
	req.FindersRaw, req.RequireCoverage = "2", true
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != "coverage-incomplete" {
		t.Fatalf("ref = %v, want coverage-incomplete", ref)
	}
	if n := phases.phaseCalls("x-cross-1") + phases.phaseCalls("x-cross-2"); n != 0 {
		t.Errorf("cross checks launched %d time(s), want none after the union failed coverage", n)
	}
}

func TestTwoFindersRequireCoverageAcceptsTheUnion(t *testing.T) {
	t.Parallel()
	req, phases := coordinatorFixture(t)
	req.FindersRaw, req.RequireCoverage = "2", true
	phases.attests = map[string]bool{"x-finder-1": true}
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("run refused: %v", ref)
	}
	manifest := readPhaseObject(t, filepath.Join(phases.dir, launcherFile))
	if status := readcommon.FieldOf(manifest, "status"); status != "complete" {
		t.Errorf("status = %v, want complete: one finder's coverage gap is no failure", status)
	}
}

const unmetSpecCoordinatorDoc = `{"schema_version":"1","findings":[` + coordinatorFinding + `],` +
	fixtureReceipts + `,"spec_checks":[` +
	`{"item":"- the record must verify quotes","status":"met",` +
	`"evidence":{"path":"a.go","line":1,"quote":"new line 1"}},` +
	`{"item":"- the record must receipt every hunk","status":"unmet",` +
	`"note":"the receipts table is not wired yet"}]}`

func TestTwoFindersHandOffBesideUnmetSpecRow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		requireCoverage bool
	}{
		{name: "require coverage", requireCoverage: true},
		{name: "no coverage requirement"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkFinderHandOffs(t, tc.requireCoverage)
		})
	}
}

func checkFinderHandOffs(t *testing.T, requireCoverage bool) {
	t.Helper()
	const handOff = ": repair stopped after round 2/2: review.json is byte-identical to round 1 (no progress); " +
		"handing the review to the union: " +
		`$.spec_checks[1].status: spec check 1 ("- the record must receipt every hunk") is unmet`
	req, phases := coordinatorFixture(t)
	req.FindersRaw, req.RoundsRaw, req.RequireCoverage = "2", "2", requireCoverage
	specContext(t, phases.dir)
	phases.finderDoc = unmetSpecCoordinatorDoc
	phases.attests = map[string]bool{"x-finder-1": true}
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("run refused: %v", ref)
	}
	manifest := readPhaseObject(t, filepath.Join(phases.dir, launcherFile))
	if status := readcommon.FieldOf(manifest, "status"); status != "complete" {
		t.Errorf("status = %v, want complete: a finder's gap beside an unmet row is the union's", status)
	}
	if n := phases.phaseCalls("x-cross-1") + phases.phaseCalls("x-cross-2"); n != 2 {
		t.Errorf("cross checks launched %d time(s), want both: neither finder failed", n)
	}
	var got []string
	for _, warning := range resp.Warnings {
		if strings.Contains(warning, "handing the review") {
			got = append(got, warning)
		}
	}
	if want := []string{"x-finder-1" + handOff, "x-finder-2" + handOff}; !slices.Equal(got, want) {
		t.Errorf("hand-off warnings = %q, want %q", got, want)
	}
}

func TestResumeSealsRequireCoverage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		first, second bool
		drift         bool
	}{
		{name: "both on", first: true, second: true},
		{name: "on then off", first: true, drift: true},
		{name: "off then on", second: true, drift: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkResumeSeal(t, tc.first, tc.second, tc.drift)
		})
	}
}

func checkResumeSeal(t *testing.T, first, second, drift bool) {
	t.Helper()
	req, commander := resumeFixture(t, "local-resume-coverage")
	commander.attests = map[string]bool{"x-finder-1": true, "x-finder-2": true}
	req.RequireCoverage = first
	interruptRun(t, req, commander, "x-finder-2")
	path := filepath.Join(commander.dir, launcherFile)
	before := readFixtureFile(t, path)
	req.RequireCoverage, req.Resume = second, true
	if drift {
		assertResumeRefused(t, req, commander, path, before, codeResumeDrift, "--require-coverage")
		return
	}
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("resume with the same flag refused: %v", ref)
	}
}

func TestRunRefusesBundleSymlink(t *testing.T) {
	t.Parallel()
	root := repairFixture(t)
	bundle := bundleDir(root)
	moved := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(bundle, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, bundle); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	cmdr := perCall(t, root, coveredReviewDoc)
	_, ref := Run(t.Context(), repairRequest(root, cmdr, "1", &collector{}))
	if ref == nil || ref.Code != "bad-config" {
		t.Fatalf("ref = %v, want bad-config for the symlinked bundle", ref)
	}
	assertSpawns(t, cmdr, 0)
}

func TestReviewGrantYieldsToOperatorPermissions(t *testing.T) {
	t.Parallel()
	root := repairFixture(t)
	state, bundle := filepath.Join(root, ".verdict", "state"), bundleDir(root)
	claude := launchRow(t, "claude")
	for _, tc := range []struct {
		pass  []string
		grant bool
	}{
		{pass: []string{"--permission-mode", "plan"}},
		{pass: []string{"--dangerously-skip-permissions"}},
		{pass: []string{"--allowedTools=Read"}},
		{pass: []string{"--tools", "Read"}},
		{pass: []string{"--model", "opus"}, grant: true},
		{pass: []string{"--verbose", "--allowedTools=Read"}},
		{pass: []string{"--verbose", "--add-dir", "/tmp"}},
		{pass: []string{"--append-system-prompt", "--permission-mode"}},
	} {
		grant, why := reviewGrant(claude, tc.pass, root, state, bundle)
		if (len(grant) == 1) != tc.grant || why != "" {
			t.Errorf("pass %q: grant = %q (%q), want granted %v", tc.pass, grant, why, tc.grant)
		}
	}
}

func TestRunWarnsWhenTheGrantIsDropped(t *testing.T) {
	t.Parallel()
	root := repairFixture(t)
	odd := filepath.Join(root, ".verdict", "state", "local-feat(api)")
	if err := os.Rename(bundleDir(root), odd); err != nil {
		t.Fatal(err)
	}
	req := repairRequest(root, &sequenced{}, "1", &collector{})
	req.Pr, req.Print = "local-feat(api)", true
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("print refused: %v", ref)
	}
	want := "claude launches without its review write grant: " + rulePathSyntax
	if !slices.ContainsFunc(resp.Warnings, func(w string) bool { return strings.HasPrefix(w, want) }) {
		t.Errorf("warnings = %q, want one naming the dropped grant", resp.Warnings)
	}
	if slices.ContainsFunc(resp.Data.Argv, func(a string) bool { return strings.HasPrefix(a, "--allowedTools=") }) {
		t.Errorf("argv = %q carries a grant for an unspellable path", resp.Data.Argv)
	}
}

func TestRepairRefusalCountsWhatItLists(t *testing.T) {
	t.Parallel()
	root := repairFixture(t)
	cmdr := perCall(t, root, invalidDoc, invalidDoc)
	_, ref := Run(t.Context(), coverageRequest(root, cmdr, "2"))
	if ref == nil {
		t.Fatal("run succeeded, want a refusal")
	}
	errs := 0
	for _, p := range ref.Problems {
		if p.Code == core.ProblemCodeCoverageIncomplete {
			t.Errorf("refusal lists the coverage item beside a shape error: %+v", p)
		}
		if p.Level == core.ProblemLevelError {
			errs++
		}
	}
	if !strings.Contains(ref.Message, fmt.Sprintf("with %d error(s)", errs)) {
		t.Errorf("message %q does not count the %d error(s) it lists", ref.Message, errs)
	}
}

func TestStageRenderStatesTheCoverageRequirement(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	recipeControl(t, root, repoRecipe)
	req := request(root, &scripted{})
	req.Print, req.Recipe, req.StageRaw, req.RequireCoverage = true, "quick", "1", true
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("print refused: %v", ref)
	}
	prompt := resp.Data.Argv[len(resp.Data.Argv)-1]
	if !strings.Contains(prompt, coverageParagraph) || !strings.Contains(prompt, `"coverage": []`) {
		t.Errorf("stage render lacks the coverage requirement:\n%s", prompt)
	}
}

func TestRunRefusesASymlinkedReviewArtifact(t *testing.T) {
	t.Parallel()
	root := repairFixture(t)
	source := filepath.Join(root, "src", "main.go")
	writeUnder(t, root, filepath.Join("src", "main.go"), "package main\n")
	if err := os.Symlink(filepath.Join("..", "..", "..", "src", "main.go"), filepath.Join(bundleDir(root), reviewFile)); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	cmdr := perCall(t, root, coveredReviewDoc)
	_, ref := Run(t.Context(), repairRequest(root, cmdr, "1", &collector{}))
	if ref == nil || ref.Code != "artifact-path-unsafe" {
		t.Fatalf("ref = %v, want artifact-path-unsafe", ref)
	}
	assertSpawns(t, cmdr, 0)
	if got, err := os.ReadFile(source); err != nil || string(got) != "package main\n" {
		t.Errorf("source = %q (%v), want it untouched", got, err)
	}
}

func TestRunNeverReadsAReviewThroughALink(t *testing.T) {
	t.Parallel()
	root := repairFixture(t)
	outside := filepath.Join(t.TempDir(), "review.json")
	cmdr := &sequenced{write: func(int) {
		if err := os.WriteFile(outside, []byte(coveredReviewDoc), 0o600); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(outside, filepath.Join(bundleDir(root), reviewFile)); err != nil {
			t.Error(err)
		}
	}}
	if _, ref := Run(t.Context(), repairRequest(root, cmdr, "1", &collector{})); ref == nil {
		t.Fatal("run graded a review read through a symlink")
	}
}

func TestRunRefusesAnUnsafeBundleEntry(t *testing.T) {
	t.Parallel()
	for name, plant := range map[string]func(t *testing.T, bundle, source string) error{
		"symlinked cost.json": func(_ *testing.T, bundle, source string) error {
			return os.Symlink(source, filepath.Join(bundle, "cost.json"))
		},
		"symlinked validation.json": func(_ *testing.T, bundle, source string) error {
			return os.Symlink(source, filepath.Join(bundle, "validation.json"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertUnsafeBundleRefused(t, plant)
		})
	}
}

func assertUnsafeBundleRefused(t *testing.T, plant func(t *testing.T, bundle, source string) error) {
	t.Helper()
	root := repairFixture(t)
	writeUnder(t, root, filepath.Join("src", "main.go"), "package main\n")
	source := filepath.Join(root, "src", "main.go")
	if err := plant(t, bundleDir(root), source); err != nil {
		t.Fatalf("plant: %v", err)
	}
	cmdr := perCall(t, root, coveredReviewDoc)
	if _, ref := Run(t.Context(), repairRequest(root, cmdr, "1", &collector{})); ref == nil || ref.Code != "artifact-path-unsafe" {
		t.Fatalf("ref = %v, want artifact-path-unsafe", ref)
	}
	assertSpawns(t, cmdr, 0)
	if got, err := os.ReadFile(source); err != nil || string(got) != "package main\n" {
		t.Errorf("source = %q (%v), want it untouched", got, err)
	}
}

func TestArtifactReadsNeverFollowALink(t *testing.T) {
	t.Parallel()
	bundle := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, reviewFile), []byte(coveredReviewDoc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, reviewFile), filepath.Join(bundle, reviewFile)); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(bundle, "x-cross-1")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	for _, path := range []string{filepath.Join(bundle, reviewFile), filepath.Join(bundle, "x-cross-1", reviewFile)} {
		assertNoReadThroughLink(t, bundle, path)
	}
}

func assertNoReadThroughLink(t *testing.T, bundle, path string) {
	t.Helper()
	args := &launchArgs{abs: path, artifact: reviewFile, target: launchTarget{evidence: bundle}}
	if raw, ref := readRoundReview(args, &core.Result{}); ref == nil {
		t.Errorf("readRoundReview read %d bytes of %s through a link", len(raw), path)
	}
	if raw, ok := crashReviewBytes(bundle, path); ok {
		t.Errorf("crashReviewBytes read %d bytes of %s through a link", len(raw), path)
	}
}

func TestRunRefusesAHardLinkedArtifact(t *testing.T) {
	t.Parallel()
	assertUnsafeBundleRefused(t, func(t *testing.T, bundle, source string) error {
		t.Helper()
		if err := os.Link(source, filepath.Join(bundle, reviewFile)); err != nil {
			t.Skipf("hard links unavailable on this filesystem: %v", err)
		}
		return nil
	})
}
