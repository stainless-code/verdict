package reportcore

import (
	"fmt"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	"github.com/stainless-code/verdict/internal/jq"
)

func TestTierGateExcludesPendingCross(t *testing.T) {
	entry := jq.NewObj("sig", "abc", "status", "open", "severity", "important", "verification",
		jq.NewObj("quote", "verified", "cross", jq.NewObj("execution_id", "execution-A", "expected", []any{"finder-2"}, "checks", []any{})))
	if tierHit(entry, 2, "") {
		t.Fatal("pending cross check counted as a confirmed blocker")
	}
}

func TestInformationalGateRequiresCrossEvidence(t *testing.T) {
	entry := jq.NewObj("sig", "abc", "status", "open", "severity", "informational", "verification",
		jq.NewObj("quote", "verified", "cross", jq.NewObj("execution_id", "execution-A", "expected", []any{"finder-2"}, "checks", []any{})))
	st := &state{
		entries: []any{entry}, execution: &panelcore.Execution{Active: true, Expected: map[string][]string{"abc": {"finder-2"}}},
		evidence: &evidenceState{kind: evidencePresent, receipt: &core.EvidenceReceipt{}},
	}
	st.flags.Check = "informational"
	if status := gateEvidenceCheck(st).Status; status != "fail" {
		t.Fatalf("informational evidence gate = %q", status)
	}
}

func pendingCrossEntry(sig, quote string) *jq.Obj {
	return jq.NewObj("sig", sig, "status", "open", "severity", "important", "verification",
		jq.NewObj("quote", quote, "cross", jq.NewObj("execution_id", "execution-A", "expected", []any{"finder-2"}, "checks", []any{})))
}

func TestPendingCrossFailsGateWithoutLiveExecution(t *testing.T) {
	cases := []struct {
		execution *panelcore.Execution
		name      string
	}{
		{name: "nil"},
		{name: "finished", execution: &panelcore.Execution{CrossRequired: true, Gap: "captured execution artifacts missing"}},
		{name: "retired", execution: &panelcore.Execution{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertCrossGateFails(t, tc.execution, 1, pendingCrossEntry("abc", "verified"))
		})
	}
}

func TestPendingCrossCountsEveryQuoteStatus(t *testing.T) {
	assertCrossGateFails(t, nil, 2, pendingCrossEntry("abc", "verified"), pendingCrossEntry("def", "unverified"))
}

func assertCrossGateFails(t *testing.T, execution *panelcore.Execution, want int, entries ...any) {
	t.Helper()
	st := &state{
		entries: entries, execution: execution,
		evidence: &evidenceState{kind: evidencePresent, receipt: &core.EvidenceReceipt{}},
	}
	st.flags.Check = "important"
	wantDetail := "a finding within the requested tier lacks a confirmed cross check"
	if want > 1 {
		wantDetail = fmt.Sprintf("%d findings within the requested tier lack a confirmed cross check", want)
	}
	dim := gateEvidenceCheck(st)
	if dim.Status != "fail" || dim.Detail != wantDetail || dim.Count == nil || *dim.Count != want {
		t.Fatalf("gate = %s %q count %v, want fail %q count %d", dim.Status, dim.Detail, dim.Count, wantDetail, want)
	}
}

// An open finding in the tier is never a pass, and the line says why it does
// not count as a blocker either.
func TestFindingsNeverPassOverAnOpenFinding(t *testing.T) {
	const twoOpen = "2 findings at-or-above important are still open and not confirmed; the first is ? (abc), " +
		"not confirmed by a second reviewer — unknown, never a pass"
	unquoted := jq.NewObj("sig", "def", "status", "open", "severity", "important", "path", "a.go", "line", 3,
		"verification", jq.NewObj("quote", "unverified"))
	for _, tc := range []struct {
		name, status, detail string
		entries              []any
	}{
		{name: "none", status: "pass", detail: "no open findings at-or-above important"},
		{
			name: "not confirmed", status: "unknown", entries: []any{pendingCrossEntry("abc", "verified")},
			detail: "? (abc) is still open, not confirmed by a second reviewer — unknown, never a pass",
		},
		{
			name: "misquoted", status: "unknown", entries: []any{unquoted},
			detail: "a.go:3 (def) is still open, and the code it quotes is not in the diff — unknown, never a pass",
		},
		{name: "two", status: "unknown", entries: []any{pendingCrossEntry("abc", "verified"), unquoted}, detail: twoOpen},
		{
			name: "below the tier", status: "pass", detail: "no open findings at-or-above important",
			entries: []any{jq.NewObj("sig", "abc", "status", "open", "severity", "informational")},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &state{entries: tc.entries}
			st.flags.Check = "important"
			if dim := gateTierCheck(st); dim.Status != tc.status || dim.Detail != tc.detail {
				t.Fatalf("findings = %s %q\nwant %s %q", dim.Status, dim.Detail, tc.status, tc.detail)
			}
		})
	}
}
