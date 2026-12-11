package recordcore

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

type costNameCase struct {
	files     map[string]string
	want      map[string]string
	name      string
	wantCode  string
	wantMsg   string
	panel     []string
	wantNamed int
	dryRun    bool
}

func TestNameCostModels(t *testing.T) {
	cases := []costNameCase{
		{
			name: "names unnamed entries and keeps every count",
			files: map[string]string{
				readcommon.CostFile: `{"at":"2026-01-01T00:00:00Z","models":[
					{"model":"m1","role":"synthesizer","input":10,"output":2},
					{"model":"m2","role":"lens","input":5,"output":1}]}`,
			},
			panel:     []string{"lead", "lens-1"},
			wantNamed: 2,
			want: map[string]string{
				readcommon.CostFile: `{"at":"2026-01-01T00:00:00Z","models":[
					{"model":"m1","role":"synthesizer","input":10,"output":2,"name":"lead"},
					{"model":"m2","role":"lens","input":5,"output":1,"name":"lens-1"}]}`,
			},
		},
		{
			name: "keeps a name the panel agrees with",
			files: map[string]string{
				readcommon.CostFile: `{"models":[
					{"name":"lead","model":"m1","input":1},
					{"model":"m2","input":2}]}`,
			},
			panel:     []string{"lead", "lens-1"},
			wantNamed: 1,
			want: map[string]string{
				readcommon.CostFile: `{"models":[
					{"name":"lead","model":"m1","input":1},
					{"model":"m2","input":2,"name":"lens-1"}]}`,
			},
		},
		{
			name: "refuses a name the panel contradicts and writes nothing",
			files: map[string]string{
				readcommon.CostFile: `{"models":[{"name":"intruder","model":"m1","input":1}]}`,
			},
			panel:    []string{"lead"},
			wantCode: codeCostEntryContradict,
			want: map[string]string{
				readcommon.CostFile: `{"models":[{"name":"intruder","model":"m1","input":1}]}`,
			},
		},
		{
			name: "refuses the object shape and writes nothing",
			files: map[string]string{
				readcommon.CostFile: `{"models":{"m1":{"input":1}}}`,
			},
			panel:    []string{"lead"},
			wantCode: codeCostModelsNotArray,
			want: map[string]string{
				readcommon.CostFile: `{"models":{"m1":{"input":1}}}`,
			},
		},
		{
			name: "refuses a panel shorter than the entries",
			files: map[string]string{
				readcommon.CostFile: `{"models":[
					{"model":"m1","input":1},
					{"model":"m2","input":2}]}`,
			},
			panel:    []string{"lead"},
			wantCode: codeCostEntryUnnamed,
			want: map[string]string{
				readcommon.CostFile: `{"models":[
					{"model":"m1","input":1},
					{"model":"m2","input":2}]}`,
			},
		},
		{
			name: "refuses with no panel at all",
			files: map[string]string{
				readcommon.CostFile: `{"models":[{"model":"m1","input":1}]}`,
			},
			wantCode: codeCostPanelUnresolved,
			want: map[string]string{
				readcommon.CostFile: `{"models":[{"model":"m1","input":1}]}`,
			},
		},
		{
			name: "refuses an undecodable record",
			files: map[string]string{
				readcommon.CostFile: `{"models":`,
			},
			panel:    []string{"lead"},
			wantCode: codeCostRecordUnreadable,
			want: map[string]string{
				readcommon.CostFile: `{"models":`,
			},
		},
		{
			name: "repairs the per-chunk records in the same pass",
			files: map[string]string{
				"chunks/chunk-1.cost.json": `{"models":[{"model":"m1","input":3}]}`,
			},
			panel:     []string{"lens-1"},
			wantNamed: 1,
			want: map[string]string{
				"chunks/chunk-1.cost.json": `{"models":[{"model":"m1","input":3,"name":"lens-1"}]}`,
			},
		},
		{
			name: "names every record of an array document from the whole panel",
			files: map[string]string{
				readcommon.CostFile: `[{"models":[{"model":"m1","input":1},{"model":"m2","input":2}]},
					{"models":[{"model":"m3","input":3},{"model":"m4","input":4}]}]`,
			},
			panel:     []string{"lead", "lens-1"},
			wantNamed: 4,
			want: map[string]string{
				readcommon.CostFile: `[{"models":[{"model":"m1","input":1,"name":"lead"},{"model":"m2","input":2,"name":"lens-1"}]},
					{"models":[{"model":"m3","input":3,"name":"lead"},{"model":"m4","input":4,"name":"lens-1"}]}]`,
			},
		},
		{
			name: "refuses when one record of an array cannot take the whole panel",
			files: map[string]string{
				readcommon.CostFile: `[{"models":[{"model":"m1","input":1}]},
					{"models":[{"model":"m2","input":2},{"model":"m3","input":3}]}]`,
			},
			panel:    []string{"lead", "lens-1"},
			wantCode: codeCostEntryUnnamed,
			want: map[string]string{
				readcommon.CostFile: `[{"models":[{"model":"m1","input":1}]},
					{"models":[{"model":"m2","input":2},{"model":"m3","input":3}]}]`,
			},
		},
		{
			name: "refuses names sitting on the wrong seat",
			files: map[string]string{
				readcommon.CostFile: `{"models":[{"name":"lens-1","input":1},{"name":"lead","input":2}]}`,
			},
			panel:    []string{"lead", "lens-1"},
			wantCode: codeCostEntryContradict,
			want: map[string]string{
				readcommon.CostFile: `{"models":[{"name":"lens-1","input":1},{"name":"lead","input":2}]}`,
			},
		},
		{
			name: "refuses a panel that names one seat twice",
			files: map[string]string{
				readcommon.CostFile: `{"models":[{"input":1},{"input":2}]}`,
			},
			panel:    []string{"lead", "lead"},
			wantCode: codeCostPanelUnresolved,
			want: map[string]string{
				readcommon.CostFile: `{"models":[{"input":1},{"input":2}]}`,
			},
		},
		{
			name: "refuses a panel seat that has no name",
			files: map[string]string{
				readcommon.CostFile: `{"models":[{"input":1}]}`,
			},
			panel:    []string{""},
			wantCode: codeCostPanelUnresolved,
			want: map[string]string{
				readcommon.CostFile: `{"models":[{"input":1}]}`,
			},
		},
		{
			name: "a contradiction in one file leaves the repairable one untouched",
			files: map[string]string{
				readcommon.CostFile:        `{"models":[{"model":"m1","input":1}]}`,
				"chunks/chunk-1.cost.json": `{"models":[{"name":"intruder","input":2}]}`,
			},
			panel:    []string{"lead"},
			wantCode: codeCostEntryContradict,
			want: map[string]string{
				readcommon.CostFile:        `{"models":[{"model":"m1","input":1}]}`,
				"chunks/chunk-1.cost.json": `{"models":[{"name":"intruder","input":2}]}`,
			},
		},
		{
			name: "skips a null record, which the rollup prices as empty",
			files: map[string]string{
				readcommon.CostFile: `[null,{"models":[{"input":1}]}]`,
			},
			panel:     []string{"lead"},
			wantNamed: 1,
			want: map[string]string{
				readcommon.CostFile: `[null,{"models":[{"input":1,"name":"lead"}]}]`,
			},
		},
		{
			name: "a null-only document has nothing to name",
			files: map[string]string{
				readcommon.CostFile: `[null]`,
			},
			panel: []string{"lead"},
			want:  map[string]string{readcommon.CostFile: `[null]`},
		},
		{
			name: "refuses a document that is not a record at all",
			files: map[string]string{
				readcommon.CostFile: `5`,
			},
			panel:    []string{"lead"},
			wantCode: codeCostRecordUnreadable,
			want:     map[string]string{readcommon.CostFile: `5`},
		},
		{
			name: "blames the offender, not the null it skipped",
			files: map[string]string{
				readcommon.CostFile: `[null,5]`,
			},
			panel:    []string{"lead"},
			wantCode: codeCostRecordUnreadable,
			wantMsg:  "entry 2 is a JSON number",
			want:     map[string]string{readcommon.CostFile: `[null,5]`},
		},
		{
			name: "numbers records by document position, not by records kept",
			files: map[string]string{
				readcommon.CostFile: `[null,{"models":[{"name":"lead"}]},{"models":[{"name":"intruder"}]}]`,
			},
			panel:    []string{"lead"},
			wantCode: codeCostEntryContradict,
			wantMsg:  "record 3",
			want: map[string]string{
				readcommon.CostFile: `[null,{"models":[{"name":"lead"}]},{"models":[{"name":"intruder"}]}]`,
			},
		},
		{
			name: "refuses an array holding one non-record entry",
			files: map[string]string{
				readcommon.CostFile: `[5,{"models":[{"input":1}]}]`,
			},
			panel:    []string{"lead"},
			wantCode: codeCostRecordUnreadable,
			want: map[string]string{
				readcommon.CostFile: `[5,{"models":[{"input":1}]}]`,
			},
		},
		{
			name: "refuses a models entry that is not an object",
			files: map[string]string{
				readcommon.CostFile: `{"models":["junk",{"input":5}]}`,
			},
			panel:    []string{"lead"},
			wantCode: codeCostModelsNotArray,
			want: map[string]string{
				readcommon.CostFile: `{"models":["junk",{"input":5}]}`,
			},
		},
		{
			name: "a dry run names nothing",
			files: map[string]string{
				readcommon.CostFile: `{"models":[{"model":"m1","input":1}]}`,
			},
			panel:     []string{"lead"},
			dryRun:    true,
			wantNamed: 1,
			want: map[string]string{
				readcommon.CostFile: `{"models":[{"model":"m1","input":1}]}`,
			},
		},
	}
	for i := range cases {
		t.Run(cases[i].name, func(t *testing.T) { runCostNameCase(t, &cases[i]) })
	}
}

func runCostNameCase(t *testing.T, tc *costNameCase) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range tc.files {
		writeCostFile(t, filepath.Join(dir, name), body)
	}
	named, _, found, ref := NameCostModels(dir, tc.panel, tc.dryRun)
	if ref == nil && !found {
		t.Fatal("every fixture carries a cost record, so a successful pass must report found")
	}
	checkCostRefusal(t, tc, named, ref)
	checkCostFiles(t, dir, tc.want)
	if tc.wantCode != "" || tc.dryRun {
		return
	}
	again, _, _, ref := NameCostModels(dir, tc.panel, false)
	if ref != nil || again != 0 {
		t.Fatalf("second pass: named %d, refusal %v; want 0 and no refusal", again, ref)
	}
}

func checkCostRefusal(t *testing.T, tc *costNameCase, named int, ref *core.RefusalError) {
	t.Helper()
	checkRefusalCode(t, tc.wantCode, named, ref)
	if named != tc.wantNamed {
		t.Errorf("named %d entries, want %d", named, tc.wantNamed)
	}
	if tc.wantMsg != "" && (ref == nil || !strings.Contains(ref.Message, tc.wantMsg)) {
		t.Errorf("refusal %v must name %q", ref, tc.wantMsg)
	}
}

func checkRefusalCode(t *testing.T, wantCode string, named int, ref *core.RefusalError) {
	t.Helper()
	if wantCode == "" {
		if ref != nil {
			t.Fatalf("want no refusal, got %q: %s", ref.Code, ref.Message)
		}
		return
	}
	if ref == nil {
		t.Fatalf("want refusal %q, got none (named %d)", wantCode, named)
	}
	if ref.Code != wantCode {
		t.Fatalf("want refusal %q, got %q: %s", wantCode, ref.Code, ref.Message)
	}
	if ref.Message == "" {
		t.Fatal("refusal carries no message")
	}
}

func checkCostFiles(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	for name, body := range want {
		got := readCostFile(t, filepath.Join(dir, name))
		if canonical(t, got) != canonical(t, body) {
			t.Errorf("%s\n got: %s\nwant: %s", name, canonical(t, got), canonical(t, body))
		}
	}
}

func TestNameCostModelsNoCostFile(t *testing.T) {
	named, _, found, ref := NameCostModels(t.TempDir(), []string{"lead"}, false)
	if ref != nil {
		t.Fatalf("an absent record must read as nothing to do, got %q: %s", ref.Code, ref.Message)
	}
	if named != 0 {
		t.Fatalf("named %d entries in an empty bundle", named)
	}
	if found {
		t.Fatal("an empty bundle must report no cost record")
	}
}

func canonical(t *testing.T, body string) string {
	t.Helper()
	doc, err := jq.Decode([]byte(body))
	if err != nil {
		if strings.TrimSpace(body) == strings.TrimSpace(`{"models":`) {
			return strings.TrimSpace(body)
		}
		t.Fatalf("decode %q: %v", body, err)
	}
	return jq.Compact(doc)
}

func writeCostFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readCostFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func TestNameCostModelsFullyNamedDocument(t *testing.T) {
	dir := t.TempDir()
	body := `{"models":[{"name":"lead","model":"m1","input":1},{"name":"lens-1","model":"m2","input":2}]}`
	writeCostFile(t, filepath.Join(dir, readcommon.CostFile), body)
	named, entries, _, ref := NameCostModels(dir, []string{"lead", "lens-1"}, false)
	if ref != nil || named != 0 {
		t.Fatalf("a fully named record must be a no-op, got named=%d refusal=%v", named, ref)
	}
	if entries != 2 {
		t.Fatalf("a no-op on a two-entry record must still report 2 entries, got %d", entries)
	}
	if got := readCostFile(t, filepath.Join(dir, readcommon.CostFile)); got != body {
		t.Fatalf("a no-op pass rewrote the file:\n got %s\nwant %s", got, body)
	}
}

func TestNameCostModelsRefusesNameOutsidePanel(t *testing.T) {
	dir := t.TempDir()
	writeCostFile(t, filepath.Join(dir, readcommon.CostFile),
		`{"models":[{"name":"intruder","model":"m1","input":1}]}`)
	_, _, _, ref := NameCostModels(dir, []string{"lead"}, false)
	if ref == nil || ref.Code != codeCostEntryContradict {
		t.Fatalf("want %q, got %v", codeCostEntryContradict, ref)
	}
}

func TestPinnedPanelReadsResolvedDefaults(t *testing.T) {
	dir := t.TempDir()
	writeCostFile(t, filepath.Join(dir, "run.json"),
		`{"schema_version":"1","name":"x","base_sha":"abc","captured_at":"2026-01-01T00:00:00Z",
		  "requires_evidence":true,"inputs_sha256":"sealed",
		  "resolved":{"defaults":{"values":{"panel":["lead","lens-1"]}}}}`)
	got, conflict := pinnedPanel(dir)
	if len(got) != 2 || got[0] != "lead" || got[1] != "lens-1" {
		t.Fatalf("pinnedPanel = %v, want [lead lens-1]", got)
	}
	if conflict != "" {
		t.Fatalf("one panel must not read as a conflict, got %q", conflict)
	}
	if panel, conflict := pinnedPanel(t.TempDir()); panel != nil || conflict != "" {
		t.Fatalf("an absent run.json must pin nothing, got %v / %q", panel, conflict)
	}
}

func TestWrittenFiles(t *testing.T) {
	if got := writtenFiles(nil); got != "" {
		t.Fatalf("a failure before any write must add no clause at all, got %q", got)
	}
	one := writtenFiles([]string{"cost.json"})
	if !strings.Contains(one, "cost.json was rewritten") || !strings.Contains(one, "is kept") {
		t.Fatalf("one file must be named singularly, got %q", one)
	}
	two := writtenFiles([]string{"cost.json", "chunk-1.cost.json"})
	if !strings.Contains(two, "cost.json, chunk-1.cost.json were rewritten") {
		t.Fatalf("both files must be named, got %q", two)
	}
}

func TestCostNameWarning(t *testing.T) {
	cases := []struct {
		want           string
		named, entries int
		found, dryRun  bool
	}{
		{named: 0, entries: 0, found: false, want: "cost names: this bundle carries no cost record to name"},
		{named: 0, entries: 0, found: true, want: "cost names: the cost record holds no models[] entry to name"},
		{named: 0, entries: 3, found: true, want: "cost names: every models[] entry already names its panel seat"},
		{named: 2, entries: 2, found: true, dryRun: true, want: "cost names: would name 2 models[] entries"},
		{named: 2, entries: 2, found: true, want: "cost names: named 2 models[] entries"},
	}
	for _, tc := range cases {
		if got := costNameWarning(tc.named, tc.entries, tc.found, tc.dryRun); !strings.HasPrefix(got, tc.want) {
			t.Fatalf("named=%d entries=%d found=%v dryRun=%v: got %q, want prefix %q",
				tc.named, tc.entries, tc.found, tc.dryRun, got, tc.want)
		}
	}
}

func TestNameCostModelsPreservesModTime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, readcommon.CostFile)
	writeCostFile(t, path, `{"models":[{"model":"m1","input":1}]}`)
	stamp := time.Date(2026, 3, 4, 5, 6, 7, 123456789, time.UTC)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatalf("stamp: %v", err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat before: %v", err)
	}
	if named, _, _, ref := NameCostModels(dir, []string{"lead"}, false); ref != nil || named != 1 {
		t.Fatalf("named=%d ref=%v, want one name and no refusal", named, ref)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	// Compare against the value the filesystem stored, not the literal: a
	// coarse-timestamp filesystem rounds the stamp it was given, and the repair
	// must preserve what is on disk rather than what was requested.
	if !info.ModTime().Equal(before.ModTime()) {
		t.Fatalf("mtime = %s, want the original %s", info.ModTime(), before.ModTime())
	}
}

func TestNameCostModelsRefusesOversizeRewrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, readcommon.CostFile)
	body, panel := oversizeCostFixture(t)
	writeCostFile(t, path, body)
	_, _, _, ref := NameCostModels(dir, panel, false)
	if ref == nil || ref.Code != codeCostRecordUnreadable {
		t.Fatalf("want %q, got %v", codeCostRecordUnreadable, ref)
	}
	if !strings.Contains(ref.Message, "cap") {
		t.Fatalf("message = %q, want it to name the cap", ref.Message)
	}
	if got := readCostFile(t, path); got != body {
		t.Fatal("a refused rewrite must leave the file byte-identical")
	}
}

func TestPlanCostNamesRefusesOversizeAtPlanTime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, readcommon.CostFile)
	body, panel := oversizeCostFixture(t)
	writeCostFile(t, path, body)
	plans, entries, found, ref := PlanCostNames(dir, panel)
	if ref == nil || ref.Code != codeCostRecordUnreadable {
		t.Fatalf("want %q from planning, got %v", codeCostRecordUnreadable, ref)
	}
	if !strings.Contains(ref.Message, "cap") {
		t.Fatalf("message = %q, want it to name the cap", ref.Message)
	}
	if plans != nil || entries != 0 || found {
		t.Fatalf("plans = %v entries = %d found = %v, want nothing planned", plans, entries, found)
	}
	if got := readCostFile(t, path); got != body {
		t.Fatal("a refusal at plan time must leave the file byte-identical")
	}
}

func TestPlanCostNamesRefusesOverCapRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, readcommon.CostFile)
	body := `{"models":[{"input":1}],"pad":"` +
		strings.Repeat("x", int(jq.MaxCostBytes)) + `"}`
	writeCostFile(t, path, body)
	_, _, _, ref := PlanCostNames(dir, []string{"lead"})
	if ref == nil || ref.Code != codeCostRecordUnreadable {
		t.Fatalf("want %q, got %v", codeCostRecordUnreadable, ref)
	}
	if !strings.Contains(ref.Message, "cap") {
		t.Fatalf("message = %q, want it to name the cap", ref.Message)
	}
	if got := readCostFile(t, path); got != body {
		t.Fatal("a refused read must leave the file byte-identical")
	}
}

func TestPlanCostNamesAcceptsAgreeingScopes(t *testing.T) {
	dir := t.TempDir()
	writeCostFile(t, filepath.Join(dir, readcommon.CostFile), `{"models":[{"input":1},{"input":2}]}`)
	writeCostFile(t, filepath.Join(dir, "run.json"),
		`{"schema_version":"1","name":"x","base_sha":"abc","captured_at":"2026-01-01T00:00:00Z",
		  "requires_evidence":true,"inputs_sha256":"sealed",
		  "resolved":{
		    "defaults":{"values":{}},
		    "files":[{"path":"verdict.toml","scopes":["web"],
		      "defaults":{"values":{"panel":["lead","lens-1"]}}},
		     {"path":"verdict.toml","scopes":["api"],
		      "defaults":{"values":{"panel":["lead","lens-1"]}}}]}}`)
	st := &svc{req: &Request{Flags: Flags{CostNames: true}}}
	pass, ref := st.planCostNames(dir)
	if ref != nil {
		t.Fatalf("two scopes pinning one panel must be accepted, got %v", ref)
	}
	if pass == nil || pass.entries != 2 {
		t.Fatalf("pass = %+v, want both entries planned", pass)
	}
	applyAndCheckNames(t, pass.plans, filepath.Join(dir, readcommon.CostFile), "lead", "lens-1")
}

func applyAndCheckNames(t *testing.T, plans []CostNamePlan, path string, seats ...string) {
	t.Helper()
	named, ref := ApplyCostNames(plans, false)
	if ref != nil {
		t.Fatalf("apply: %v", ref)
	}
	if named != len(seats) {
		t.Fatalf("named = %d, want %d", named, len(seats))
	}
	got := readCostFile(t, path)
	for _, seat := range seats {
		if !strings.Contains(got, `"name": "`+seat+`"`) {
			t.Fatalf("record = %s, want the adopted panel's %q", got, seat)
		}
	}
}

func TestNameCostModelsRefusesWhenRecordChangedAfterPlanning(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, readcommon.CostFile)
	writeCostFile(t, path, `{"models":[{"input":1}]}`)
	plans, _, _, ref := PlanCostNames(dir, []string{"lead"})
	if ref != nil || len(plans) != 1 {
		t.Fatalf("plans = %d ref = %v, want one plan", len(plans), ref)
	}
	newer := `{"models":[{"input":1}],"runs":9}`
	time.Sleep(2 * time.Millisecond)
	writeCostFile(t, path, newer)
	if _, ref := ApplyCostNames(plans, false); ref == nil || ref.Code != codeCostRecordUnreadable {
		t.Fatalf("want %q, got %v", codeCostRecordUnreadable, ref)
	}
	if got := readCostFile(t, path); got != newer {
		t.Fatalf("record = %s, want the newer bytes kept", got)
	}
}

func oversizeCostFixture(t *testing.T) (body string, panel []string) {
	t.Helper()
	entries := make([]string, 3000)
	for i := range entries {
		entries[i] = `{"model":"m` + strconv.Itoa(i) + `","input":1}`
	}
	head := `{"models":[` + strings.Join(entries, ",") + `],"pad":"`
	tail := `"}`
	pad := int(jq.MaxCostBytes) - len(head) - len(tail) - 20000
	if pad <= 0 {
		t.Fatalf("fixture arithmetic left no room: %d", pad)
	}
	body = head + strings.Repeat("x", pad) + tail
	if int64(len(body)) >= jq.MaxCostBytes {
		t.Fatalf("fixture is already over the cap at %d bytes", len(body))
	}
	panel = make([]string, len(entries))
	for i := range panel {
		panel[i] = "lead-" + strconv.Itoa(i)
	}
	return body, panel
}

func TestPlanCostNamesRefusesScopedPanel(t *testing.T) {
	dir := t.TempDir()
	writeCostFile(t, filepath.Join(dir, readcommon.CostFile), `{"models":[{"input":1},{"input":2}]}`)
	writeCostFile(t, filepath.Join(dir, "run.json"),
		`{"schema_version":"1","name":"x","base_sha":"abc","captured_at":"2026-01-01T00:00:00Z",
		  "requires_evidence":true,"inputs_sha256":"sealed",
		  "resolved":{
		    "defaults":{"values":{"panel":["lead","lens-1"]}},
		    "files":[{"path":"verdict.toml","scopes":["web"],
		      "defaults":{"values":{"panel":["lead","lens-9"]}}}]}}`)
	st := &svc{req: &Request{Flags: Flags{CostNames: true}}}
	if _, ref := st.planCostNames(dir); ref == nil || ref.Code != codeCostPanelUnresolved {
		t.Fatalf("want %q, got %v", codeCostPanelUnresolved, ref)
	} else if !strings.Contains(ref.Message, "web") || !strings.Contains(ref.Message, "lens-9") {
		t.Fatalf("message = %q, want the scope and its panel named", ref.Message)
	}
	st.req.Flags.CostPanel = []string{"lead", "lens-9"}
	pass, ref := st.planCostNames(dir)
	if ref != nil {
		t.Fatalf("an explicit panel must be accepted, got %v", ref)
	}
	if pass == nil || pass.entries != 2 {
		t.Fatalf("pass = %+v, want one entry planned", pass)
	}
}
