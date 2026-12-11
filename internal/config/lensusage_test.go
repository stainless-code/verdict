package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

func lensPlan() *Plan {
	two := 2
	return &Plan{Groups: []PlanGroup{
		{ID: "group-a", Label: "alpha", MaxLenses: &two},
		{ID: "group-c", Label: "gamma"},
	}}
}

func sharedPlan() *Plan {
	one, two := 1, 2
	return &Plan{Groups: []PlanGroup{
		{ID: "group-a", Label: "alpha", MaxLenses: &one},
		{ID: "group-b", Label: "beta", MaxLenses: &two},
	}}
}

func mixedPlan() *Plan {
	two, zero := 2, 0
	return &Plan{Groups: []PlanGroup{
		{ID: "group-a", Label: "alpha", MaxLenses: &two},
		{ID: "group-b", Label: "beta", MaxLenses: &zero},
	}}
}

func entry(group string, labels ...string) core.LensUsage {
	if labels == nil {
		labels = []string{}
	}
	return core.LensUsage{Group: group, Labels: labels}
}

type lensCase struct {
	name        string
	plan        func() *Plan
	state       string
	entries     []core.LensUsage
	wantGroups  []int
	wantKnown   []bool
	wantReason  []string
	wantUnknown []string
}

func TestEvaluateLensUsage(t *testing.T) {
	for _, tt := range evaluateCases() {
		t.Run(tt.name, func(t *testing.T) {
			plan := lensPlan()
			if tt.plan != nil {
				plan = tt.plan()
			}
			evaluated := EvaluateLensUsage(plan, tt.state, tt.entries)
			assertLensCase(t, &evaluated, &tt)
		})
	}
}

func evaluateCases() []lensCase {
	return []lensCase{
		{
			name: "within cap", state: LensUsageRecorded,
			entries:    []core.LensUsage{entry("group-a", "correctness", "security")},
			wantGroups: []int{2, 0}, wantKnown: []bool{true, false},
		},
		{
			name: "over cap", state: LensUsageRecorded,
			entries:    []core.LensUsage{entry("group-a", "correctness", "security", "docs")},
			wantGroups: []int{3, 0}, wantKnown: []bool{true, false},
			wantReason: []string{LensOverCap},
		},
		{
			name: "repeated label counts once", state: LensUsageRecorded,
			entries:    []core.LensUsage{entry("group-a", "correctness", "correctness")},
			wantGroups: []int{1, 0}, wantKnown: []bool{true, false},
		},
		{
			name: "mixed work and explicit zero", plan: mixedPlan, state: LensUsageRecorded,
			entries:    []core.LensUsage{entry("group-a", "correctness", "security"), entry("group-b")},
			wantGroups: []int{2, 0}, wantKnown: []bool{true, true},
		},
		{
			name: "explicit empty array attests zero for every group", plan: mixedPlan, state: LensUsageRecorded,
			wantGroups: []int{0, 0}, wantKnown: []bool{true, true},
		},
		{
			name: "absent usage is unknown not zero", plan: mixedPlan, state: LensUsageAbsent,
			wantGroups: []int{0, 0}, wantKnown: []bool{false, false},
			wantReason: []string{LensUsageUnknown, LensUsageUnknown},
		},
		{
			name: "unreadable usage is unknown not zero", plan: mixedPlan, state: LensUsageMalformed,
			wantGroups: []int{0, 0}, wantKnown: []bool{false, false},
			wantReason: []string{LensUsageUnknown, LensUsageUnknown},
		},
		{
			name: "unbound record is unknown not zero", plan: mixedPlan, state: LensUsageUnbound,
			wantGroups: []int{0, 0}, wantKnown: []bool{false, false},
			wantReason: []string{LensUsageUnknown, LensUsageUnknown},
		},
		{
			name: "group A entry cannot satisfy capped group B", plan: sharedPlan, state: LensUsageRecorded,
			entries:    []core.LensUsage{entry("group-a", "correctness")},
			wantGroups: []int{1, 0}, wantKnown: []bool{true, false},
			wantReason: []string{LensUsageUnknown},
		},
		{
			name: "a shared label counts against each group", plan: sharedPlan, state: LensUsageRecorded,
			entries:    []core.LensUsage{entry("group-a", "review"), entry("group-b", "review", "security")},
			wantGroups: []int{1, 2}, wantKnown: []bool{true, true},
		},
		{
			name: "unknown group satisfies no capped group", plan: mixedPlan, state: LensUsageRecorded,
			entries:    []core.LensUsage{entry("group-zzz", "correctness")},
			wantGroups: []int{0, 0}, wantKnown: []bool{false, false},
			wantReason: []string{LensUsageUnknown, LensUsageUnknown, LensUnbound}, wantUnknown: []string{"group-zzz"},
		},
		{
			name: "duplicate group entry is ambiguous", plan: mixedPlan, state: LensUsageRecorded,
			entries:    []core.LensUsage{entry("group-a", "correctness"), entry("group-a", "security")},
			wantGroups: []int{1, 0}, wantKnown: []bool{false, false},
			wantReason: []string{LensAmbiguous, LensUsageUnknown},
		},
	}
}

func assertLensCase(t *testing.T, usage *LensUsage, want *lensCase) {
	t.Helper()
	assertLensCounts(t, usage.Groups, want.wantGroups, want.wantKnown)
	assertLensReasons(t, usage.Violations(), want.wantReason)
	if got, expected := len(usage.Unknown), len(want.wantUnknown); got != expected {
		t.Fatalf("unknown = %v, want %v", usage.Unknown, want.wantUnknown)
	}
}

func assertLensCounts(t *testing.T, groups []LensGroupUsage, wantCounts []int, wantKnown []bool) {
	t.Helper()
	if len(groups) != len(wantCounts) {
		t.Fatalf("groups = %d, want %d", len(groups), len(wantCounts))
	}
	for i, count := range wantCounts {
		if got := groups[i].Count; got != count {
			t.Errorf("group %d count = %d, want %d", i, got, count)
		}
	}
	for i, known := range wantKnown {
		if got := groups[i].Known; got != known {
			t.Errorf("group %d known = %v, want %v", i, got, known)
		}
	}
}

func assertLensReasons(t *testing.T, violations []LensViolation, want []string) {
	t.Helper()
	reasons := make([]string, 0, len(violations))
	for _, violation := range violations {
		reasons = append(reasons, violation.Reason)
	}
	if len(reasons) != len(want) {
		t.Fatalf("reasons = %v, want %v", reasons, want)
	}
	for i := range reasons {
		if reasons[i] != want[i] {
			t.Errorf("reason %d = %q, want %q", i, reasons[i], want[i])
		}
	}
}

const (
	lensFixtureRun    = "7"
	lensFixtureInputs = "f00dfeed"
)

func lensRunState() *RunState {
	return &RunState{
		Name: lensFixtureRun, InputsSHA256: lensFixtureInputs,
		Resolved: &Resolved{Plan: *mixedPlan()},
	}
}

func costBody(lenses string) string {
	return `{"schema_version":"2","effort":"standard","run":"` + lensFixtureRun +
		`","inputs_sha256":"` + lensFixtureInputs + `","lenses":` + lenses + `}`
}

func TestReadLensUsageDistinguishesPresence(t *testing.T) {
	tests := []struct {
		name  string
		body  string
		state string
	}{
		{name: "no file", state: LensUsageAbsent},
		{name: "no lenses key", body: `{"schema_version":"2","run":"7","inputs_sha256":"f00dfeed"}`, state: LensUsageAbsent},
		{name: "null lenses", body: costBody("null"), state: LensUsageAbsent},
		{name: "legacy strings", body: costBody(`["correctness"]`), state: LensUsageMalformed},
		{name: "missing labels", body: costBody(`[{"group":"group-a"}]`), state: LensUsageMalformed},
		{name: "null labels", body: costBody(`[{"group":"group-a","labels":null}]`), state: LensUsageMalformed},
		{name: "empty array", body: costBody(`[]`), state: LensUsageRecorded},
		{name: "grouped", body: costBody(`[{"group":"group-a","labels":["x"]}]`), state: LensUsageRecorded},
		{name: "explicit zero group", body: costBody(`[{"group":"group-b","labels":[]}]`), state: LensUsageRecorded},
		{name: "record array", body: `[` + costBody(`[{"group":"group-a","labels":["x"]}]`) + `]`, state: LensUsageRecorded},
		{name: "no binding", body: `{"schema_version":"2","lenses":[{"group":"group-a","labels":["x"]}]}`, state: LensUsageUnbound},
		{name: "foreign run", body: `{"schema_version":"2","run":"8","inputs_sha256":"f00dfeed","lenses":[]}`, state: LensUsageUnbound},
		{name: "foreign inputs", body: `{"schema_version":"2","run":"7","inputs_sha256":"beef","lenses":[]}`, state: LensUsageUnbound},
		{name: "version one", body: `{"schema_version":"1","run":"7","inputs_sha256":"f00dfeed","lenses":[]}`, state: LensUsageVersion},
		{name: "duplicate keys", body: `{"schema_version":"2","run":"7","run":"7","inputs_sha256":"f00dfeed","lenses":[]}`, state: LensUsageMalformed},
		{name: "trailing document", body: costBody(`[]`) + `{"schema_version":"2"}`, state: LensUsageMalformed},
		{name: "unknown entry field", body: costBody(`[{"group":"group-a","labels":["x"],"note":"ok"}]`), state: LensUsageMalformed},
		{name: "unknown record field", body: `{"schema_version":"2","run":"7","inputs_sha256":"f00dfeed","sneaky":true,"lenses":[]}`, state: LensUsageMalformed},
		{name: "history picks the last bound record", body: `[` + costBody(`[{"group":"group-a","labels":["x","y"]}]`) + `,` + costBody(`[{"group":"group-a","labels":["x"]}]`) + `]`, state: LensUsageRecorded},
		{name: "incomplete last record does not fall back", body: `[` + costBody(`[{"group":"group-a","labels":["x"]}]`) + `,{"schema_version":"2","run":"7","inputs_sha256":"f00dfeed"}]`, state: LensUsageAbsent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertReaderState(t, costDir(t, tt.body), tt.state)
		})
	}
}

func costDir(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if body == "" {
		return dir
	}
	if err := os.WriteFile(filepath.Join(dir, "cost.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func assertReaderState(t *testing.T, dir, state string) {
	t.Helper()
	if usage := ReadLensUsage(lensRunState(), dir); usage.State != state {
		t.Fatalf("state = %q, want %q", usage.State, state)
	}
}

func TestMalformedRecordCannotCertifyCappedWork(t *testing.T) {
	dir := costDir(t, costBody(`[{"group":"group-a","labels":["x"]},{"group":"group-b"}]`))
	usage := ReadLensUsage(lensRunState(), dir)
	if usage.State != LensUsageMalformed {
		t.Fatalf("state = %q, want malformed", usage.State)
	}
	if usage.Groups[0].Known {
		t.Fatal("a malformed record certified group-a")
	}
	for _, violation := range usage.Violations() {
		if violation.GroupID == "group-a" && violation.Reason != LensUsageUnknown {
			t.Fatalf("group-a reason = %q, want %q", violation.Reason, LensUsageUnknown)
		}
	}
	retained := EvaluateLensUsage(mixedPlan(), LensUsageMalformed, []core.LensUsage{entry("group-a", "x")})
	if retained.Groups[0].Known {
		t.Fatal("a retained partial entry certified group-a outside the reader")
	}
}

func TestReadLensUsageCountsOnlyTheBoundRecord(t *testing.T) {
	dir := t.TempDir()
	body := `[` + costBody(`[{"group":"group-a","labels":["x","y","z"]}]`) + `,` +
		costBody(`[{"group":"group-a","labels":["x"]},{"group":"group-b","labels":[]}]`) + `]`
	if err := os.WriteFile(filepath.Join(dir, "cost.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	usage := ReadLensUsage(lensRunState(), dir)
	if usage.State != LensUsageRecorded {
		t.Fatalf("state = %q, want recorded", usage.State)
	}
	if got := usage.Groups[0].Count; got != 1 {
		t.Fatalf("group-a count = %d, want 1 (last bound record only)", got)
	}
	if got := usage.Groups[1].Known; !got {
		t.Fatal("group-b explicit zero lost its known attestation")
	}
	if violations := usage.Violations(); len(violations) != 0 {
		t.Fatalf("violations = %v, want none within cap", violations)
	}
}

func TestReadLensUsageRefusesForeignCapture(t *testing.T) {
	dir := t.TempDir()
	body := `{"schema_version":"2","run":"8","inputs_sha256":"f00dfeed","lenses":[]}`
	if err := os.WriteFile(filepath.Join(dir, "cost.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	usage := ReadLensUsage(lensRunState(), dir)
	if usage.State != LensUsageUnbound {
		t.Fatalf("state = %q, want unbound", usage.State)
	}
	violations := usage.Violations()
	if len(violations) != 2 {
		t.Fatalf("violations = %v, want one per capped group", violations)
	}
	for _, violation := range violations {
		if violation.Reason != LensUsageUnknown {
			t.Fatalf("reason = %q, want %q", violation.Reason, LensUsageUnknown)
		}
	}
}

func TestCostRecordEncodesGroupedLenses(t *testing.T) {
	raw, err := json.Marshal(core.CostRecord{
		SchemaVersion: "2",
		Lenses: []core.LensUsage{
			{Group: "group-a", Labels: []string{"correctness"}},
			{Group: "group-b", Labels: []string{}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schema_version":"2","lenses":[{"group":"group-a","labels":["correctness"]},{"group":"group-b","labels":[]}]}`
	if string(raw) != want {
		t.Fatalf("cost record = %s, want %s", raw, want)
	}
}

func TestReadLensUsageOpenFailureStaysUnreadable(t *testing.T) {
	assertReaderState(t, filepath.Join(t.TempDir(), "invalid\x00path"), LensUsageMalformed)
}

func TestReadLensUsageNamesTheUnregisteredField(t *testing.T) {
	body := `{"schema_version":"2","effort":"standard","run":"` + lensFixtureRun +
		`","inputs_sha256":"` + lensFixtureInputs + `","notes":"spent more","lenses":[]}`
	usage := ReadLensUsage(lensRunState(), costDir(t, body))
	if usage.State != LensUsageMalformed {
		t.Fatalf("state = %q, want malformed", usage.State)
	}
	for _, needle := range []string{`"notes"`, "schema_version 2"} {
		if !strings.Contains(usage.Problem, needle) {
			t.Fatalf("problem = %q, want it to name %q", usage.Problem, needle)
		}
	}
	violations := usage.Violations()
	if len(violations) != 2 {
		t.Fatalf("violations = %v, want one per capped group", violations)
	}
	if !strings.Contains(violations[0].Detail, `"notes"`) {
		t.Fatalf("detail = %q, want it to carry the field name", violations[0].Detail)
	}
}

func TestReadLensUsageRefusesEmptyFieldName(t *testing.T) {
	head := `{"schema_version":"2","run":"` + lensFixtureRun + `","inputs_sha256":"` + lensFixtureInputs + `",`
	bodies := []string{
		head + `"":true,"lenses":[]}`,
		head + `"":true,"notes":"spent more","lenses":[]}`,
	}
	for _, body := range bodies {
		usage := ReadLensUsage(lensRunState(), costDir(t, body))
		if usage.State != LensUsageMalformed {
			t.Fatalf("%s: state = %q, want malformed", body, usage.State)
		}
		if !strings.Contains(usage.Problem, `top-level field ""`) {
			t.Fatalf("%s: problem = %q, want it to name the empty field", body, usage.Problem)
		}
	}
}

func TestReadLensUsageCertifiesOlderVersionedBinding(t *testing.T) {
	body := `[{"schema_version":"2","run":"` + lensFixtureRun + `","inputs_sha256":"` +
		lensFixtureInputs + `","lenses":[{"group":"group-a","labels":["older"]}]},` +
		`{"run":"` + lensFixtureRun + `","inputs_sha256":"` + lensFixtureInputs +
		`","lenses":[{"group":"group-a","labels":["newest"]}]}]`
	usage := ReadLensUsage(lensRunState(), costDir(t, body))
	if usage.State != LensUsageRecorded {
		t.Fatalf("state = %q, want recorded from the older versioned binding", usage.State)
	}
	if len(usage.Groups) == 0 || !usage.Groups[0].Known {
		t.Fatalf("groups = %+v, want the versioned record's lens evidence", usage.Groups)
	}
	if lenses := usage.Groups[0].Lenses; len(lenses) != 1 || lenses[0] != "older" {
		t.Fatalf("lenses = %v, want the older record's evidence", lenses)
	}
}

func TestReadLensUsageRefusesForeignVersion(t *testing.T) {
	body := `{"schema_version":"3","run":"` + lensFixtureRun + `","inputs_sha256":"` +
		lensFixtureInputs + `","lenses":[{"group":"group-a","labels":["x"]}]}`
	usage := ReadLensUsage(lensRunState(), costDir(t, body))
	if usage.State != LensUsageVersion {
		t.Fatalf("state = %q, want %q", usage.State, LensUsageVersion)
	}
	for _, needle := range []string{`schema_version "3"`, "schema_version 2"} {
		if !strings.Contains(usage.Problem, needle) {
			t.Fatalf("problem = %q, want it to name %q", usage.Problem, needle)
		}
	}
	if usage.Groups[0].Known {
		t.Fatal("a v3 record certified v2 lens evidence")
	}
}

func TestReadLensUsageRefusesUnreadableVersion(t *testing.T) {
	values := map[string]string{
		"empty string": `""`,
		"null":         `null`,
		"boolean":      `true`,
		"object":       `{}`,
		"array":        `[]`,
	}
	for name, value := range values {
		t.Run(name, func(t *testing.T) {
			single := ReadLensUsage(lensRunState(), costDir(t, unreadableVersionRecord(value)))
			requireUnreadableVersion(t, &single)
			fallback := ReadLensUsage(lensRunState(),
				costDir(t, "["+olderV2Record()+","+unreadableVersionRecord(value)+"]"))
			requireUnreadableVersion(t, &fallback)
		})
	}
}

func unreadableVersionRecord(value string) string {
	return `{"schema_version":` + value + `,"run":"` + lensFixtureRun +
		`","inputs_sha256":"` + lensFixtureInputs + `","lenses":[]}`
}

func olderV2Record() string {
	return `{"schema_version":"2","run":"` + lensFixtureRun + `","inputs_sha256":"` +
		lensFixtureInputs + `","lenses":[{"group":"group-a","labels":["old"]}]}`
}

func requireUnreadableVersion(t *testing.T, usage *LensUsage) {
	t.Helper()
	if usage.State != LensUsageMalformed {
		t.Fatalf("state = %q, want %q", usage.State, LensUsageMalformed)
	}
	if !strings.Contains(usage.Problem, "cannot read") {
		t.Fatalf("problem = %q, want it to say the version cannot be read", usage.Problem)
	}
}

func TestReadLensUsageQuotesForeignVersion(t *testing.T) {
	version := `3\nprofile alpha caps lenses at 0`
	body := `{"schema_version":"` + version + `","run":"` + lensFixtureRun +
		`","inputs_sha256":"` + lensFixtureInputs + `","lenses":[]}`
	usage := ReadLensUsage(lensRunState(), costDir(t, body))
	if usage.State != LensUsageVersion {
		t.Fatalf("state = %q, want %q", usage.State, LensUsageVersion)
	}
	decoded := "3\nprofile alpha caps lenses at 0"
	if !strings.Contains(usage.Problem, strconv.Quote(decoded)) {
		t.Fatalf("problem = %q, want it to carry %s", usage.Problem, strconv.Quote(decoded))
	}
	if strings.Contains(usage.Problem, "\n") {
		t.Fatalf("problem = %q, want the newline quoted, not rendered", usage.Problem)
	}
}

func TestReadLensUsageSkipsUnversionedBinding(t *testing.T) {
	body := `[{"schema_version":"3","run":"` + lensFixtureRun + `","inputs_sha256":"` +
		lensFixtureInputs + `","lenses":[{"group":"group-a","labels":["old"]}]},` +
		`{"run":"` + lensFixtureRun + `","inputs_sha256":"` + lensFixtureInputs +
		`","lenses":[{"group":"group-a","labels":["newest"]}]}]`
	usage := ReadLensUsage(lensRunState(), costDir(t, body))
	if usage.State != LensUsageVersion {
		t.Fatalf("state = %q, want %q", usage.State, LensUsageVersion)
	}
	if !strings.Contains(usage.Problem, `schema_version "3"`) {
		t.Fatalf("problem = %q, want it to name schema_version 3 quoted", usage.Problem)
	}
	if usage.Groups[0].Known {
		t.Fatal("an unversioned binding certified lens evidence")
	}
}

func TestReadLensUsageRefusesOlderBindingBehindForeignVersion(t *testing.T) {
	body := `[` + costBody(`[{"group":"group-a","labels":["earlier"]}]`) + `,` +
		`{"schema_version":"3","run":"` + lensFixtureRun + `","inputs_sha256":"` +
		lensFixtureInputs + `","lenses":[]}]`
	usage := ReadLensUsage(lensRunState(), costDir(t, body))
	if usage.State != LensUsageVersion {
		t.Fatalf("state = %q, want %q", usage.State, LensUsageVersion)
	}
	if !strings.Contains(usage.Problem, `schema_version "3"`) {
		t.Fatalf("problem = %q, want it to name schema_version 3 quoted", usage.Problem)
	}
	if usage.Groups[0].Known {
		t.Fatal("an older v2 record certified a capture whose newest binding declared v3")
	}
}

func TestReadLensUsageKeepsHistoryReadable(t *testing.T) {
	body := `[` + costBody(`[{"group":"group-a","labels":["x"]}]`) + `,` +
		`{"schema_version":"2","run":"` + lensFixtureRun + `","inputs_sha256":"` +
		lensFixtureInputs + `","notes":"later","lenses":[]}]`
	usage := ReadLensUsage(lensRunState(), costDir(t, body))
	if usage.State != LensUsageMalformed {
		t.Fatalf("state = %q, want malformed", usage.State)
	}
	if usage.Groups[0].Known {
		t.Fatal("an older record certified a capture whose newest bound record was refused")
	}
}
