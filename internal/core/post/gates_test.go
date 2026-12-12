package postcore

import (
	"errors"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/validation"
)

func gateTestState(t *testing.T, entries []any, rs *config.RunState) *state {
	t.Helper()
	st := policyTestState(entries, rs)
	st.dir = t.TempDir()
	st.bundle = nil
	return st
}

func TestApproveGateDeferredOnlyBlocks(t *testing.T) {
	st := gateTestState(t, []any{jq.NewObj("status", "deferred")}, nil)
	st.flags.Approve = "true"
	ref := st.approveGate()
	if ref == nil || ref.Code != "approve-blocked" {
		t.Fatalf("deferred-only approve gate = %v, want approve-blocked", ref)
	}
	if want := "refusing APPROVE with 0 open + 1 deferred findings (triage or pass --force)"; ref.Message != want {
		t.Fatalf("message = %q, want %q", ref.Message, want)
	}

	st.flags.Force = true
	if ref := st.approveGate(); ref != nil || st.event != "APPROVE" {
		t.Fatalf("forced deferred-only approve = %v, event %q; want nil and APPROVE", ref, st.event)
	}
}

func TestLegacyRecheckGateCountsUnknownThreads(t *testing.T) {
	thread := `{"isResolved":false,"path":"a.go","comments":{"nodes":[{"body":"thread",` +
		`"author":{"login":"someone-else"},"viewerDidAuthor":false}],"totalCount":1}}`
	stdout := `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},` +
		`"nodes":[` + thread + `,` + thread + `,` + thread + `]}}}}}`

	dir := t.TempDir()
	var warnings []string
	st := postTestState(dir, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Flags{Approve: "true"}, &warnings)
	st.req.Commander = &scriptCommander{t: t, out: map[string]scriptResult{
		ghThreadsKey("7"): {stdout: stdout},
	}}
	st.merged.Entries = []any{jq.NewObj("status", "open")}
	st.event = "APPROVE"

	ref := st.legacyRecheckGate(t.Context())
	if ref == nil || ref.Code != "approve-blocked" {
		t.Fatalf("live recheck gate = %v, want approve-blocked", ref)
	}
	want := "refusing APPROVE: 3 live open thread(s) vs 1 local open finding(s) — " +
		"2 thread(s) the store does not know about (fetch + triage them, or re-run with --force)"
	if ref.Message != want {
		t.Fatalf("message = %q, want %q", ref.Message, want)
	}
}

type rigorGateCase struct {
	receipt    *recordcore.ValidationResult
	name       string
	wantCode   string
	force      bool
	wantForced bool
}

func TestRigorGateModes(t *testing.T) {
	violation := validation.Violation{
		Sig: "abcdefg123456", Severity: "important", Rigor: "said", Floor: "walked",
	}
	tests := []rigorGateCase{
		{name: "nil receipt", receipt: nil},
		{name: "warn mode with violation", receipt: &recordcore.ValidationResult{
			Mode: "warn", Violations: []validation.Violation{violation},
		}},
		{name: "gate mode without violations", receipt: &recordcore.ValidationResult{Mode: "gate"}},
		{name: "gate mode with violation", wantCode: "rigor-below-floor", receipt: &recordcore.ValidationResult{
			Mode: "gate", Violations: []validation.Violation{violation},
		}},
		{name: "gate mode with violation forced", force: true, wantForced: true, receipt: &recordcore.ValidationResult{
			Mode: "gate", Violations: []validation.Violation{violation},
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { checkRigorGateCase(t, &tc) })
	}
}

func checkRigorGateCase(t *testing.T, tc *rigorGateCase) {
	t.Helper()
	st := gateTestState(t, nil, nil)
	st.merged.Validation = tc.receipt
	st.flags.Force = tc.force
	ref := st.rigorGate()
	gotCode := ""
	if ref != nil {
		gotCode = ref.Code
	}
	if gotCode != tc.wantCode {
		t.Fatalf("gate = %v, want code %q", ref, tc.wantCode)
	}
	wantForced := 0
	if tc.wantForced {
		wantForced = 1
	}
	if len(st.forced) != wantForced {
		t.Fatalf("forced = %+v, want %d entries", st.forced, wantForced)
	}
	if tc.wantForced && (st.forced[0].Reason != "rigor-below-floor" ||
		len(st.forced[0].Sigs) != 1 || st.forced[0].Sigs[0] != "abcdefg") {
		t.Fatalf("forced = %+v, want rigor-below-floor for sig abcdefg", st.forced)
	}
}

func TestValidateFloorVocabulary(t *testing.T) {
	for _, floor := range []string{"", "off", "critical", "important", "informational"} {
		st := gateTestState(t, nil, nil)
		st.flags.MinSeverity = floor
		if ref := st.validateFloor(); ref != nil {
			t.Errorf("floor %q refused: %v, want nil", floor, ref)
		}
	}

	st := gateTestState(t, nil, nil)
	st.flags.MinSeverity = "bogus"
	ref := st.validateFloor()
	if ref == nil || ref.Code != "bad-min-severity" {
		t.Fatalf("bogus floor gate = %v, want bad-min-severity", ref)
	}
	if want := "pass critical|important|informational|off"; ref.Message != want {
		t.Fatalf("message = %q, want %q", ref.Message, want)
	}
}

func TestWithholdingSummaryNilUnlabelledAndFloored(t *testing.T) {
	empty := gateTestState(t, nil, nil)
	if got := empty.withholdingSummary(); got != nil {
		t.Fatalf("empty summary = %+v, want nil", got)
	}

	critical := "critical"
	scoped := gateTestState(t, []any{jq.NewObj("path", "vendor/lib.go", "severity", nil)}, &config.RunState{
		Resolved: &config.Resolved{
			Files: []config.FileResolution{{
				Path: "vendor/lib.go",
				Defaults: config.ResolvedDefaults{
					Values: config.EffectiveDefaults{PostMinSeverity: &critical},
				},
			}},
		},
	})
	got := scoped.withholdingSummary()
	if got == nil || got.Total != 0 || got.Unlabelled != 1 {
		t.Fatalf("scoped-floor summary = %+v, want Total 0 and Unlabelled 1", got)
	}

	floored := gateTestState(t, nil, nil)
	floored.flags.MinSeverity = "critical"
	if got := floored.withholdingSummary(); got == nil || got.Total != 0 || got.Unlabelled != 0 {
		t.Fatalf("floored summary = %+v, want a non-nil empty summary", got)
	}
}

func TestApplyApprovedFlag(t *testing.T) {
	tests := []struct {
		name     string
		start    string
		approval *core.ApprovalReceipt
		want     string
	}{
		{name: "recorded approval applies", start: "false", approval: &core.ApprovalReceipt{Approved: true}, want: "true"},
		{name: "recorded refusal stays", start: "false", approval: &core.ApprovalReceipt{Approved: false}, want: "false"},
		{name: "nil approval stays", start: "false", approval: nil, want: "false"},
		{name: "explicit approve stays", start: "true", approval: &core.ApprovalReceipt{Approved: false}, want: "true"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st := gateTestState(t, nil, nil)
			st.flags.Approve = tc.start
			st.merged.Approval = tc.approval
			st.applyApprovedFlag()
			if st.flags.Approve != tc.want {
				t.Fatalf("approve flag = %q, want %q", st.flags.Approve, tc.want)
			}
		})
	}
}

type anchorGapCase struct {
	name         string
	caps         core.HostCapabilities
	moved        int
	wantWithheld bool
	wantBodyWarn bool
}

func TestRecordAnchorGap(t *testing.T) {
	noAnchors := core.HostCapabilities{Provider: "github", Fetch: true, Post: true}
	withAnchors := core.HostCapabilities{Provider: "github", Fetch: true, Post: true, InlineAnchors: true}
	tests := []anchorGapCase{
		{name: "moved findings without anchors", caps: noAnchors, moved: 1, wantWithheld: true, wantBodyWarn: true},
		{name: "moved findings with anchors", caps: withAnchors, moved: 1},
		{name: "nothing moved without anchors", caps: noAnchors, moved: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { checkAnchorGapCase(t, &tc) })
	}
}

func checkAnchorGapCase(t *testing.T, tc *anchorGapCase) {
	t.Helper()
	st := gateTestState(t, nil, nil)
	st.recordAnchorGap(tc.caps, tc.moved)
	joined := strings.Join(st.warnings, "\n")
	warned := strings.Contains(joined, "1 finding(s) posted in the body instead")
	if warned != tc.wantBodyWarn {
		t.Fatalf("warnings = %q, body-anchor warning present = %v, want %v", joined, warned, tc.wantBodyWarn)
	}
	wantWithheld := 0
	if tc.wantWithheld {
		wantWithheld = 1
	}
	if len(st.withheld) != wantWithheld {
		t.Fatalf("withheld = %+v, want %d entries", st.withheld, wantWithheld)
	}
	if tc.wantWithheld && (st.withheld[0].Capability != "inline_anchors" ||
		st.withheld[0].Reason != "no-inline-anchors" || st.withheld[0].RequestedEvent != "") {
		t.Fatalf("withheld = %+v, want inline_anchors/no-inline-anchors", st.withheld)
	}
}

type authorGateCase struct {
	meErr       error
	name        string
	wantEvent   string
	wantWarning string
	wantAbsent  string
}

func TestAuthorGateSelfLoginLookup(t *testing.T) {
	tests := []authorGateCase{
		{
			name:        "lookup failure warns and keeps APPROVE (current behavior)",
			meErr:       errors.New("login lookup failed"),
			wantEvent:   "APPROVE",
			wantWarning: "could not verify PR authorship",
			wantAbsent:  "self-authored PR",
		},
		{name: "lookup names the author", wantEvent: "COMMENT", wantWarning: "self-authored PR — binding verdict downgraded to COMMENT"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { checkAuthorGateCase(t, &tc) })
	}
}

func checkAuthorGateCase(t *testing.T, tc *authorGateCase) {
	t.Helper()
	dir := t.TempDir()
	if err := writeTestFile(dir+"/PR.json", `{"author":{"login":"octocat"}}`); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	st := postTestState(dir, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Flags{}, &warnings)
	st.event = "APPROVE"
	st.meLoaded, st.me, st.meErr = true, "octocat", tc.meErr

	if ref := st.authorGate(t.Context()); ref != nil {
		t.Fatalf("author gate = %v, want nil", ref)
	}
	if st.event != tc.wantEvent {
		t.Fatalf("event = %q, want %q", st.event, tc.wantEvent)
	}
	joined := strings.Join(st.warnings, "\n")
	if !strings.Contains(joined, tc.wantWarning) {
		t.Fatalf("warnings = %q, want %q", joined, tc.wantWarning)
	}
	if tc.wantAbsent != "" && strings.Contains(joined, tc.wantAbsent) {
		t.Fatalf("warnings = %q, must not contain %q", joined, tc.wantAbsent)
	}
}
