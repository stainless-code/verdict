package run

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const docsRoles = "## docs\n- a.go\n- old.go\n- notes.txt\n- elsewhere.txt\n"

const sensitiveCapture = `{"schema_version":"1","resolved":{"defaults":{"values":{"sensitive_paths":["**/a.go"]},` +
	`"origins":{"sensitive_paths":{"layer":"repo","source":"base"}}}}}`

const budgetCapture = `{"schema_version":"1","resolved":{"defaults":{"values":{"budget":"auto"},` +
	`"origins":{"budget":{"layer":"repo","source":"base"}}}}}`

const documentedFiles = `"files":[{"path":"a.go"},{"path":"old.go"},{"path":"notes.txt"},{"path":"elsewhere.txt"}]`

const documentedHead = `{"headRefOid":"head",` + documentedFiles + `}`

func docsOnlyBundle(t *testing.T) (root, dir string) {
	t.Helper()
	root = fixtureRoot(t)
	dir = bundleDir(root)
	writeUnder(t, dir, "roles.txt", docsRoles)
	writeUnder(t, dir, "PR.json", `{"number":42,"state":"OPEN",`+documentedFiles+`}`)
	return root, dir
}

func sizedCoordinatorFixture(t *testing.T) (*core.RunRequest, *phaseCommander) {
	t.Helper()
	req, commander := coordinatorFixture(t)
	writeUnder(t, commander.dir, "PR.json", documentedHead)
	return req, commander
}

func launcherObject(t *testing.T, dir string) *jq.Obj {
	t.Helper()
	return readPhaseObject(t, filepath.Join(dir, launcherFile))
}

func budgetOf(t *testing.T, obj *jq.Obj) *jq.Obj {
	t.Helper()
	budget, ok := readcommon.FieldOf(obj, "budget").(*jq.Obj)
	if !ok {
		t.Fatalf("no budget object in %s", obj.MarshalCompact())
	}
	return budget
}

func dataBudget(t *testing.T, data *core.RunData) *jq.Obj {
	t.Helper()
	wire := core.Wire(data.Budget)
	obj, ok := wire.(*jq.Obj)
	if !ok {
		t.Fatalf("data.budget = %T; want an object", wire)
	}
	return obj
}

func assertBudget(t *testing.T, budget *jq.Obj, want map[string]any) {
	t.Helper()
	for key, expected := range want {
		got := readcommon.FieldOf(budget, key)
		switch wantTyped := expected.(type) {
		case []string:
			assertBudgetStrings(t, key, got, wantTyped)
		case int:
			assertBudgetInt(t, key, got, wantTyped)
		default:
			assertBudgetScalar(t, key, got, wantTyped)
		}
	}
}

func assertBudgetStrings(t *testing.T, key string, got any, want []string) {
	t.Helper()
	if _, ok := got.([]any); !ok {
		t.Errorf("budget.%s = %v; want a JSON array", key, got)
		return
	}
	var values []string
	for _, item := range jq.Elements(got) {
		values = append(values, jq.StrOf(item))
	}
	if !slices.Equal(values, want) {
		t.Errorf("budget.%s = %q; want %q", key, values, want)
	}
}

func assertBudgetInt(t *testing.T, key string, got any, want int) {
	t.Helper()
	if n, ok := intOf(got); !ok || n != want {
		t.Errorf("budget.%s = %v; want %d", key, got, want)
	}
}

func assertBudgetScalar(t *testing.T, key string, got, want any) {
	t.Helper()
	text, ok := want.(string)
	if !ok {
		t.Fatalf("budget.%s expectation %v is not a string literal", key, want)
	}
	if jq.StrOf(got) != text {
		t.Errorf("budget.%s = %v; want %q", key, got, want)
	}
}

func TestBudgetAutoLightensDocsOnly(t *testing.T) {
	t.Parallel()
	root, dir := docsOnlyBundle(t)
	commander := &scripted{write: func() { writeReview(t, dir) }}
	req := request(root, commander)
	req.FindersRaw = ""
	req.BudgetRaw = "auto"
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	if commander.calls != 1 || response.Data.Execution != nil {
		t.Fatalf("launches = %d, execution = %+v; want the single-finder shape", commander.calls, response.Data.Execution)
	}
	assertBudget(t, dataBudget(t, response.Data), map[string]any{
		"tier": "light", "source": "flag", "requested": "auto", "files": 4,
		"diff_bytes": len(fixtureDiff), "finders": 1, "cross_check": "off",
		"reasons": []string{"docs-or-test-only"},
	})
	assertBudget(t, budgetOf(t, launcherObject(t, dir)), map[string]any{
		"tier": "light", "finders": 1, "cross_check": "off", "source": "flag",
		"reasons": []string{"docs-or-test-only"},
	})
}

const renamedHead = `{"number":42,"state":"OPEN","headRefOid":"head","files":[` +
	`{"path":"a.go","previous_filename":"auth/token.go"},` +
	`{"path":"old.go"},{"path":"notes.txt"},{"path":"elsewhere.txt"}]}`

const renamedDiff = `diff --git a/src/app.go b/src/app.go
--- a/src/app.go
+++ b/src/app.go
@@ -1 +1 @@
-old
+new
diff --git a/auth/token.go b/lib/token.go
similarity index 95%
rename from auth/token.go
rename to lib/token.go
`

const combinedHead = `{"number":42,"state":"OPEN","headRefOid":"head","files":[` +
	`{"path":"a.go"},{"path":"old.go"},{"path":"notes.txt"},` +
	`{"path":"elsewhere.txt"},{"path":"lib/token.go"}]}`

const renameSection = "diff --git a/auth/token.go b/lib/token.go\n" +
	"similarity index 95%\nrename from auth/token.go\nrename to lib/token.go\n"

func TestBudgetRenameCombinesPRJSONAndDiff(t *testing.T) {
	t.Parallel()
	req, commander := sizedCoordinatorFixture(t)
	writeUnder(t, commander.dir, "PR.json", combinedHead)
	writeUnder(t, commander.dir, "full.diff", fixtureDiff+renameSection)
	req.FindersRaw = ""
	req.BudgetRaw = "auto"
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	assertPhaseGroups(t, commander.launched(),
		[]string{"x-finder-1", "x-finder-2"}, []string{"x-cross-1", "x-cross-2"})
	assertBudget(t, dataBudget(t, response.Data), map[string]any{
		"tier": "deep", "requested": "auto", "files": 5, "finders": 2,
		"reasons": []string{"sensitive-path: **/auth/**"},
	})
}

func TestBudgetRenameFromPRJSON(t *testing.T) {
	t.Parallel()
	req, commander := sizedCoordinatorFixture(t)
	writeUnder(t, commander.dir, "PR.json", renamedHead)
	req.FindersRaw = ""
	req.BudgetRaw = "auto"
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	assertPhaseGroups(t, commander.launched(),
		[]string{"x-finder-1", "x-finder-2"}, []string{"x-cross-1", "x-cross-2"})
	assertBudget(t, dataBudget(t, response.Data), map[string]any{
		"tier": "deep", "requested": "auto", "files": 4, "finders": 2,
		"reasons": []string{"sensitive-path: **/auth/**"},
	})
}

func TestBudgetRenameFromDiff(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeUnder(t, dir, "full.diff", renamedDiff)
	st := &state{req: &core.RunRequest{BudgetRaw: "auto"}}
	recorded, ref := st.resolveBudget(dir, nil)
	if ref != nil {
		t.Fatal(ref)
	}
	if recorded.Tier != "deep" || recorded.Files != 2 || recorded.DiffBytes != len(renamedDiff) {
		t.Fatalf("budget = %+v; want deep over 2 files and %d bytes", recorded, len(renamedDiff))
	}
	if want := []string{"sensitive-path: **/auth/**"}; !slices.Equal(recorded.Reasons, want) {
		t.Fatalf("reasons = %q; want %q", recorded.Reasons, want)
	}
}

func intOf(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	default:
		return jq.IntOf(v)
	}
}

func TestBudgetAutoEscalatesSensitivePath(t *testing.T) {
	t.Parallel()
	req, commander := sizedCoordinatorFixture(t)
	writeCapture(t, commander.dir, sensitiveCapture)
	req.FindersRaw = ""
	req.BudgetRaw = "auto"
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	assertPhaseGroups(t, commander.launched(),
		[]string{"x-finder-1", "x-finder-2"}, []string{"x-cross-1", "x-cross-2"})
	assertBudget(t, dataBudget(t, response.Data), map[string]any{
		"tier": "deep", "requested": "auto", "finders": 2, "cross_check": "opposite-finder",
		"reasons": []string{"sensitive-path: **/a.go"},
	})
	assertBudget(t, budgetOf(t, launcherObject(t, commander.dir)), map[string]any{
		"tier": "deep", "finders": 2, "reasons": []string{"sensitive-path: **/a.go"},
	})
	capture := readPhaseObject(t, filepath.Join(commander.dir, "run.json"))
	if got := readcommon.FieldOf(capture, "finder_source"); got != "budget" {
		t.Fatalf("finder_source = %v; want budget", got)
	}
}

func TestBudgetConfigDefault(t *testing.T) {
	t.Parallel()
	root, dir := docsOnlyBundle(t)
	writeCapture(t, dir, budgetCapture)
	commander := &scripted{write: func() { writeReview(t, dir) }}
	req := request(root, commander)
	req.FindersRaw = ""
	req.BudgetRaw = ""
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	if commander.calls != 1 {
		t.Fatalf("launches = %d; want 1", commander.calls)
	}
	assertBudget(t, dataBudget(t, response.Data), map[string]any{
		"tier": "light", "source": "config", "requested": "auto", "finders": 1,
		"reasons": []string{"docs-or-test-only"},
	})
}

func TestFinderFlagOutranksBudgetFlag(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	dir := bundleDir(root)
	commander := &scripted{write: func() { writeReview(t, dir) }}
	req := request(root, commander)
	req.BudgetRaw = "deep"
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	if commander.calls != 1 || response.Data.Execution != nil {
		t.Fatalf("launches = %d; want --finders 1 to win", commander.calls)
	}
	assertBudget(t, dataBudget(t, response.Data), map[string]any{
		"tier": "deep", "requested": "deep", "finders": 1, "cross_check": "off",
		"overridden_by": "finders", "reasons": []string{},
	})
}

func TestFinderFlagSkipsCapturedBudget(t *testing.T) {
	t.Parallel()
	req, commander := sizedCoordinatorFixture(t)
	writeCapture(t, commander.dir, budgetCapture)
	req.FindersRaw = "2"
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	assertPhaseGroups(t, commander.launched(),
		[]string{"x-finder-1", "x-finder-2"}, []string{"x-cross-1", "x-cross-2"})
	if response.Data.Budget != nil {
		t.Fatalf("data.budget = %+v; want absent", response.Data.Budget)
	}
	if _, present := launcherObject(t, commander.dir).Get("budget"); present {
		t.Fatalf("an explicit --finders recorded a budget it never consulted: %s",
			launcherObject(t, commander.dir).MarshalCompact())
	}
}

func TestBudgetFlagOutranksCapturedFinders(t *testing.T) {
	t.Parallel()
	req, commander := sizedCoordinatorFixture(t)
	writeCapture(t, commander.dir,
		`{"schema_version":"1","resolved":{"defaults":{"values":{"finders":1},"origins":{"finders":{"layer":"repo","source":"base"}}}}}`)
	req.FindersRaw = ""
	req.BudgetRaw = "standard"
	response, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	assertPhaseGroups(t, commander.launched(),
		[]string{"x-finder-1", "x-finder-2"}, []string{"x-cross-1", "x-cross-2"})
	assertBudget(t, dataBudget(t, response.Data), map[string]any{
		"tier": "standard", "source": "flag", "requested": "standard", "finders": 2,
	})
}

func TestBudgetRenderingRefusesTwoFinders(t *testing.T) {
	t.Parallel()
	req, commander := sizedCoordinatorFixture(t)
	writeCapture(t, commander.dir, sensitiveCapture)
	req.BudgetRaw = "auto"
	req.FindersRaw = ""
	req.Print = true
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != "bad-flags" || !strings.Contains(ref.Message, "--finders 1") {
		t.Fatalf("refusal = %v", ref)
	}
	if launched := commander.launched(); len(launched) != 0 {
		t.Fatalf("render launched %v", launched)
	}
	if _, err := os.Stat(filepath.Join(commander.dir, launcherFile)); !os.IsNotExist(err) {
		t.Fatalf("render wrote the launcher record: %v", err)
	}
}

func TestBudgetInvalidValuesRefuse(t *testing.T) {
	t.Parallel()
	t.Run("flag", assertInvalidBudgetFlag)
	t.Run("captured", assertInvalidCapturedBudget)
}

func assertInvalidBudgetFlag(t *testing.T) {
	t.Helper()
	root := fixtureRoot(t)
	commander := &scripted{write: func() {}}
	req := request(root, commander)
	req.BudgetRaw = "fast"
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != "bad-flags" || ref.Message != "--budget must be auto|light|standard|deep" {
		t.Fatalf("refusal = %v", ref)
	}
	if commander.calls != 0 {
		t.Fatalf("an invalid --budget launched %d processes", commander.calls)
	}
}

func assertInvalidCapturedBudget(t *testing.T) {
	t.Helper()
	root := fixtureRoot(t)
	dir := bundleDir(root)
	writeCapture(t, dir,
		`{"schema_version":"1","resolved":{"defaults":{"values":{"budget":"fast"}}}}`)
	commander := &scripted{write: func() { writeReview(t, dir) }}
	req := request(root, commander)
	req.FindersRaw = ""
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != "bad-flags" || !strings.Contains(ref.Message, "captured budget must be") {
		t.Fatalf("refusal = %v", ref)
	}
	if commander.calls != 0 {
		t.Fatalf("an invalid captured budget launched %d processes", commander.calls)
	}
}

func TestDrainNeverReachesTheClassifier(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	dir := bundleDir(root)
	commander := &scripted{write: func() {
		writeUnder(t, dir, drainFile, `{"schema_version":"1"}`)
	}}
	req := request(root, commander)
	req.FindersRaw = ""
	req.BudgetRaw = "deep"
	response, ref := Drain(t.Context(), req, "digest")
	if ref != nil {
		t.Fatal(ref)
	}
	if commander.calls != 1 || response.Data.Budget != nil {
		t.Fatalf("launches = %d, budget = %+v; want one finder and no budget", commander.calls, response.Data.Budget)
	}
	manifest := launcherObject(t, dir)
	if _, present := manifest.Get("budget"); present {
		t.Fatalf("drain recorded a budget: %s", manifest.MarshalCompact())
	}
}

func TestNoBudgetKeepsArtifactsUnchanged(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	dir := bundleDir(root)
	commander := &scripted{write: func() { writeReview(t, dir) }}
	response, ref := Run(t.Context(), request(root, commander))
	if ref != nil {
		t.Fatal(ref)
	}
	if response.Data.Budget != nil {
		t.Fatalf("data.budget = %+v; want absent", response.Data.Budget)
	}
	manifest := launcherObject(t, dir)
	if _, present := manifest.Get("budget"); present {
		t.Fatalf("launcher.json grew a budget without one being asked for: %s", manifest.MarshalCompact())
	}
}

type lineRecorder struct {
	lines []string
}

func (r *lineRecorder) Human(line string) { r.lines = append(r.lines, line) }
func (r *lineRecorder) Warn(string)       {}
func (r *lineRecorder) Diag(string)       {}

func TestBudgetHumanLineNamesTheDecision(t *testing.T) {
	req, commander := sizedCoordinatorFixture(t)
	writeCapture(t, commander.dir, sensitiveCapture)
	recorder := &lineRecorder{}
	req.Progress = recorder
	req.FindersRaw = ""
	req.BudgetRaw = "auto"
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	const want = "review budget: deep (4 files, 960 bytes) — sensitive-path: **/a.go"
	if !slices.Contains(recorder.lines, want) {
		t.Fatalf("human lines = %q; want %q among them", recorder.lines, want)
	}
}
