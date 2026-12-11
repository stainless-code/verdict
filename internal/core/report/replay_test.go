package reportcore_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
)

func writeCapturedPolicy(t *testing.T, cfg *core.Config) {
	t.Helper()
	captureRun(t, cfg, nil)
}

func captureRun(t *testing.T, cfg *core.Config, personal *config.PersonalSettings) {
	t.Helper()
	resolved, ref := config.Resolve(&config.Inputs{
		Repo:     cfg,
		Personal: personal,
		Files:    []config.FileInput{{Path: "notes.txt"}},
	})
	if ref != nil {
		t.Fatalf("Resolve: %v", ref)
	}
	rs := &config.RunState{
		BaseSHA:  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Trusted:  true,
		Resolved: resolved,
		Root:     config.RootSet(cfg, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"),
	}
	dir := filepath.Join(".", ".verdict", "state", "5101")
	if serr := config.WriteRunState(dir, rs); serr != nil {
		t.Fatalf("WriteRunState: %v", serr)
	}
	if _, cref := controls.Resolve(t.Context(), nil, &controls.Request{
		BundleDir: dir, Root: ".", BaseSHA: rs.BaseSHA, AllowHead: true,
	}); cref != nil {
		t.Fatalf("controls.Resolve: %v", cref)
	}
}

func replayOver(t *testing.T, cfg *core.Config, candidate string) *reportcore.PolicyReplay {
	t.Helper()
	req := fixture(t, "["+securityFinding+"]")
	writeCapturedPolicy(t, cfg)
	writeFile(t, "candidate.json", candidate)
	replay, ref := reportcore.Replay(context.Background(), &reportcore.Request{ReadRequest: req, Flags: reportcore.Flags{Policy: "candidate.json"}})
	if ref != nil {
		t.Fatalf("Replay refusal: %v", ref)
	}
	return replay
}

func complianceDimension(t *testing.T, decision reportcore.Decision) core.GateDimension {
	t.Helper()
	for _, dim := range decision.Dimensions {
		if dim.ID == "compliance" {
			return dim
		}
	}
	t.Fatalf("decision has no compliance dimension: %+v", decision.Dimensions)
	return core.GateDimension{}
}

const strictPolicy = `{"schema_version":"1","requirements":{"block_clauses":[` +
	`{"name":"security-critical","threshold":"critical","categories":["security"]}]}}`

func TestReplayStricterPolicyFailsTheGate(t *testing.T) {
	replay := replayOver(t, &core.Config{SchemaVersion: "1"}, strictPolicy)

	if !replay.Captured.GatePassed {
		t.Fatalf("captured policy fails the gate on an empty policy: %+v", replay.Captured)
	}
	if replay.Candidate.GatePassed {
		t.Fatalf("candidate block clause passed the gate over an open critical security finding: %+v", replay.Candidate)
	}
	if got := complianceDimension(t, replay.Candidate); got.Status != "fail" {
		t.Fatalf("candidate compliance status = %q; want fail (dimension %+v)", got.Status, got)
	}
}

func TestReplayLooserPolicyPassesTheGate(t *testing.T) {
	strict := &core.Config{
		SchemaVersion: "1",
		Requirements: &core.ConfigRequirements{BlockClauses: []core.BlockClause{
			{Name: "security-critical", Threshold: "critical", Categories: []string{"security"}},
		}},
	}
	replay := replayOver(t, strict, `{"schema_version":"1"}`)

	if replay.Captured.GatePassed {
		t.Fatalf("captured block clause passed over an open critical security finding: %+v", replay.Captured)
	}
	if !replay.Candidate.GatePassed {
		t.Fatalf("candidate without the clause still failed the gate: %+v", replay.Candidate)
	}
}

func TestReplayIdenticalPolicyKeepsDecision(t *testing.T) {
	replay := replayOver(t, &core.Config{SchemaVersion: "1"}, `{"schema_version":"1"}`)

	if !replay.Captured.GatePassed || !replay.Candidate.GatePassed {
		t.Fatalf("identical policies disagree on the gate: captured=%+v candidate=%+v",
			replay.Captured, replay.Candidate)
	}
	if len(replay.Captured.Dimensions) != len(replay.Candidate.Dimensions) {
		t.Fatalf("identical policies produced %d and %d dimensions",
			len(replay.Captured.Dimensions), len(replay.Candidate.Dimensions))
	}
	if replay.Captured.Approved != replay.Candidate.Approved {
		t.Fatalf("identical policies disagree on approval: captured=%v candidate=%v",
			replay.Captured.Approved, replay.Candidate.Approved)
	}
}

func TestReplayMovesIncludesAddedAndRemovedDimensions(t *testing.T) {
	added := (&reportcore.PolicyReplay{
		Captured:  reportcore.Decision{GatePassed: true, Approved: true, Dimensions: []core.GateDimension{{ID: "spec", Status: "pass"}}},
		Candidate: reportcore.Decision{GatePassed: false, Dimensions: []core.GateDimension{{ID: "spec", Status: "pass"}, {ID: "compliance", Status: "fail"}}},
	}).Moves()
	if want := []reportcore.DimensionMove{{ID: "compliance", Before: reportcore.AbsentDimension, After: "fail"}}; !slices.Equal(added, want) {
		t.Fatalf("added-dimension moves = %#v; want %#v", added, want)
	}
	removed := (&reportcore.PolicyReplay{
		Captured:  reportcore.Decision{GatePassed: false, Dimensions: []core.GateDimension{{ID: "spec", Status: "pass"}, {ID: "compliance", Status: "fail"}}},
		Candidate: reportcore.Decision{GatePassed: true, Dimensions: []core.GateDimension{{ID: "spec", Status: "pass"}}},
	}).Moves()
	if want := []reportcore.DimensionMove{{ID: "compliance", Before: "fail", After: reportcore.AbsentDimension}}; !slices.Equal(removed, want) {
		t.Fatalf("removed-dimension moves = %#v; want %#v", removed, want)
	}
}

func TestReplayDropsCapturedRootChecksTheCandidateRemoved(t *testing.T) {
	captured := &core.Config{SchemaVersion: "1", Requirements: &core.ConfigRequirements{
		RequireChecks: []string{"head-current"},
	}}
	replay := replayOver(t, captured, `{"schema_version":"1"}`)

	if got := complianceDimension(t, replay.Captured); got.Status != "unknown" {
		t.Fatalf("captured compliance status = %q; want unknown on a pending head-current check", got.Status)
	}
	if !replay.Candidate.GatePassed {
		t.Fatalf("candidate that dropped the required check still fails the gate: %+v", replay.Candidate)
	}
	for _, dim := range replay.Candidate.Dimensions {
		if dim.ID == "compliance" {
			t.Fatalf("candidate carries a compliance dimension with no policy in force: %+v", dim)
		}
	}
	want := []reportcore.DimensionMove{{ID: "compliance", Before: "unknown", After: reportcore.AbsentDimension}}
	if got := replay.Moves(); !slices.Equal(got, want) {
		t.Fatalf("moves = %+v; want %+v (the removed requirement must read as a change)", got, want)
	}
}

func refusedReplay(t *testing.T, flags *reportcore.Flags) *core.RefusalError {
	t.Helper()
	req := fixture(t, "["+securityFinding+"]")
	writeCapturedPolicy(t, &core.Config{})
	flags.Policy = "candidate.json"
	writeFile(t, "candidate.json", `{"schema_version":"1"}`)
	_, ref := reportcore.Replay(context.Background(), &reportcore.Request{ReadRequest: req, Flags: *flags})
	if ref == nil {
		t.Fatalf("replay accepted flags it must refuse: %+v", *flags)
	}
	return ref
}

func TestReplayRefusesGateFlagsAtTheCore(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags reportcore.Flags
	}{
		{name: "check", flags: reportcore.Flags{Check: "critical"}},
		{name: "completeness", flags: reportcore.Flags{Completeness: true}},
		{name: "coverage", flags: reportcore.Flags{Coverage: "require"}},
		{name: "max-risk", flags: reportcore.Flags{MaxRisk: "high"}},
		{name: "compare", flags: reportcore.Flags{CompareSet: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := refusedReplay(t, &tc.flags)
			if ref.Code != "bad-flags" {
				t.Fatalf("code = %q; want bad-flags (%s)", ref.Code, ref.Message)
			}
		})
	}
}

func TestReplayRefusesACandidateItCannotUse(t *testing.T) {
	for _, tc := range []struct {
		name      string
		path      string
		candidate string
		wantCode  string
	}{
		{name: "malformed", path: "candidate.json", candidate: "{not json", wantCode: config.CodeBadConfig},
		{name: "unknown-key", path: "candidate.json", candidate: `{"typo":true}`, wantCode: config.CodeBadConfig},
		{name: "unreadable", path: "missing.json", wantCode: "bad-flags"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := refusedCandidate(t, tc.path, tc.candidate)
			if ref.Code != tc.wantCode {
				t.Fatalf("code = %q; want %q (%s)", ref.Code, tc.wantCode, ref.Message)
			}
		})
	}
}

func refusedCandidate(t *testing.T, path, candidate string) *core.RefusalError {
	t.Helper()
	policy := filepath.Join(t.TempDir(), path)
	req := fixture(t, "["+securityFinding+"]")
	writeCapturedPolicy(t, &core.Config{})
	if candidate != "" {
		if err := os.WriteFile(policy, []byte(candidate), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	replay, ref := reportcore.Replay(context.Background(), &reportcore.Request{
		ReadRequest: req, Flags: reportcore.Flags{Policy: policy},
	})
	if ref != nil {
		return ref
	}
	b, rerr := os.ReadFile(policy)
	cfg, pref := config.Parse(b)
	_, serr := os.Stat(policy)
	t.Fatalf("accepted: policy=%q readerr=%v bytes=%q parseerr=%v cfg=%v staterr=%v replay=%+v",
		policy, rerr, string(b), pref, cfg, serr, replay)
	return nil
}

func TestReplayKeepsTheCapturedPrivacyConflict(t *testing.T) {
	clause := `"requirements":{"block_clauses":[` +
		`{"name":"docs-block","threshold":"critical","categories":["docs"]}]}`
	req := fixture(t, "["+securityFinding+"]")
	captureRun(t, &core.Config{SchemaVersion: "1", Requirements: &core.ConfigRequirements{
		BlockClauses: []core.BlockClause{{
			Name: "docs-block", Threshold: "critical", Categories: []string{"docs"},
		}},
	}}, &config.PersonalSettings{
		Privacy: config.PersonalPrivacy{Exclusions: []string{"notes.txt"}},
	})
	writeFile(t, "candidate.json", `{"schema_version":"1",`+clause+`}`)
	replay, ref := reportcore.Replay(context.Background(), &reportcore.Request{
		ReadRequest: req, Flags: reportcore.Flags{Policy: "candidate.json"},
	})
	if ref != nil {
		t.Fatalf("Replay refusal: %v", ref)
	}
	captured := complianceDimension(t, replay.Captured)
	if captured.Status != "fail" {
		t.Fatalf("captured compliance status = %q; want fail on the withheld notes.txt (%+v)", captured.Status, captured)
	}
	candidate := complianceDimension(t, replay.Candidate)
	if candidate.Status != captured.Status {
		t.Fatalf("candidate compliance status = %q; want %q — the personal exclusion withheld the same file", candidate.Status, captured.Status)
	}
}
