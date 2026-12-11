package reportcore_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
)

const violatedItem = "the manual names context.txt"

const metItem = "the directive names context.txt"

func specCheck(item, status string) core.SpecCheck {
	return core.SpecCheck{
		Item:     item,
		Status:   status,
		Evidence: core.SpecEvidence{Path: "notes.txt", Quote: "the quoted line", Line: 2},
	}
}

func writeRecordWithSpecChecks(t *testing.T, checks []core.SpecCheck) {
	t.Helper()
	rec := core.Record{
		SchemaVersion: "1",
		Status:        "pr",
		Head:          storeHeadSHA,
		Evidence: &core.EvidenceReceipt{
			Head:       storeHeadSHA,
			DiffSHA256: strings.Repeat("d", 64),
			Receipts:   core.EvidenceReceipts{Total: 2, Covered: 2, Complete: true},
			Spec:       core.EvidenceSpec{Total: len(checks), Covered: len(checks), Min: 80, Met: true},
		},
		SpecChecks: checks,
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal record: %v", err)
	}
	writeFile(t, ".verdict/state/5101/record.json", string(raw))
}

func runSpecGate(t *testing.T, flags *reportcore.Flags, checks []core.SpecCheck) *reportcore.Response {
	t.Helper()
	req := fixture(t, "[]")
	writeRecordWithSpecChecks(t, checks)
	resp, ref := reportcore.Run(context.Background(), &reportcore.Request{ReadRequest: req, Flags: *flags})
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	return resp
}

func specDim(t *testing.T, resp *reportcore.Response) core.GateDimension {
	t.Helper()
	if resp.Gate == nil {
		t.Fatal("run composed no gate")
	}
	for _, dim := range resp.Gate.Dimensions {
		if dim.ID == "spec" {
			return dim
		}
	}
	t.Fatalf("spec dimension missing from %+v", resp.Gate.Dimensions)
	return core.GateDimension{}
}

func assertSpecDim(t *testing.T, resp *reportcore.Response, status string, count int, detail string) {
	t.Helper()
	dim := specDim(t, resp)
	if dim.Status != status {
		t.Errorf("spec status = %q, want %q", dim.Status, status)
	}
	if dim.Count == nil || *dim.Count != count {
		t.Errorf("spec count = %v, want %d", dim.Count, count)
	}
	if dim.Detail != detail {
		t.Errorf("spec detail = %q, want %q", dim.Detail, detail)
	}
}

func assertApprovalWithheld(t *testing.T, resp *reportcore.Response) {
	t.Helper()
	if resp.Data.Approval == nil || resp.Data.Approval.Approved {
		t.Fatalf("approval = %+v, want withheld", resp.Data.Approval)
	}
	if want := "violated spec check"; resp.Data.Approval.Reason != want {
		t.Errorf("approval reason = %q, want %q", resp.Data.Approval.Reason, want)
	}
}

func assertSpecPasses(t *testing.T, resp *reportcore.Response) {
	t.Helper()
	if resp.GateFailed {
		t.Errorf("GateFailed = true, want false\n%s", dimSummary(resp))
	}
	if resp.Data.Approval == nil || !resp.Data.Approval.Approved {
		t.Errorf("approval = %+v, want approved", resp.Data.Approval)
	}
	assertSpecDim(t, resp, "pass", 0, "no violated spec check")
}

func TestRunReportCheckSpecViolationFailsGate(t *testing.T) {
	resp := runSpecGate(t, &reportcore.Flags{Check: "important"}, []core.SpecCheck{
		specCheck(metItem, "met"),
		specCheck(violatedItem, "violated"),
	})
	assertApprovalWithheld(t, resp)
	if !resp.GateFailed {
		t.Errorf("GateFailed = false; a gate must not pass while approval withholds\n%s", dimSummary(resp))
	}
	assertSpecDim(t, resp, "fail", 1, "violated spec check: "+violatedItem)
}

func TestRunReportCheckSpecCheckCount(t *testing.T) {
	resp := runSpecGate(t, &reportcore.Flags{Check: "important"}, []core.SpecCheck{
		specCheck(violatedItem, "violated"),
		specCheck(metItem, "met"),
		specCheck("the toc names context", "violated"),
	})
	if !resp.GateFailed {
		t.Error("GateFailed = false, want true")
	}
	assertSpecDim(t, resp, "fail", 2, "2 violated spec checks: "+violatedItem)
}

func TestRunReportCheckSpecCheckPasses(t *testing.T) {
	tests := []struct {
		name   string
		checks []core.SpecCheck
	}{
		{name: "met", checks: []core.SpecCheck{specCheck(metItem, "met")}},
		{name: "na", checks: []core.SpecCheck{specCheck(metItem, "n/a")}},
		{
			name:   "mixed-met-and-na",
			checks: []core.SpecCheck{specCheck(metItem, "met"), specCheck("the toc names context", "n/a")},
		},
		{name: "absent"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertSpecPasses(t, runSpecGate(t, &reportcore.Flags{Check: "important"}, tc.checks))
		})
	}
}

func TestRunReportSpecDimensionOnEveryGateMode(t *testing.T) {
	tests := []struct {
		name  string
		flags reportcore.Flags
	}{
		{name: "completeness-only", flags: reportcore.Flags{Completeness: true, Live: "skip"}},
		{name: "coverage", flags: reportcore.Flags{Coverage: "warn", Live: "skip"}},
		{name: "max-risk", flags: reportcore.Flags{MaxRisk: "critical"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertSpecFails(t, runSpecGate(t, &tc.flags, []core.SpecCheck{specCheck(violatedItem, "violated")}))
		})
	}
}

func assertSpecFails(t *testing.T, resp *reportcore.Response) {
	t.Helper()
	if dim := specDim(t, resp); dim.Status != "fail" {
		t.Errorf("spec status = %q, want fail", dim.Status)
	}
	if !resp.GateFailed {
		t.Errorf("GateFailed = false, want true\n%s", dimSummary(resp))
	}
}

const unmetItem = "the retry budget resets on 429"

func unmetCheck(item, note string) core.SpecCheck {
	return core.SpecCheck{Item: item, Status: "unmet", Note: note}
}

func assertWithheldReason(t *testing.T, resp *reportcore.Response, want string) {
	t.Helper()
	if resp.Data.Approval == nil || resp.Data.Approval.Approved {
		t.Fatalf("approval = %+v, want withheld", resp.Data.Approval)
	}
	if resp.Data.Approval.Reason != want {
		t.Errorf("approval reason = %q, want %q", resp.Data.Approval.Reason, want)
	}
}

func TestRunReportCheckUnmetSpecFailsGate(t *testing.T) {
	resp := runSpecGate(t, &reportcore.Flags{Check: "important"}, []core.SpecCheck{
		specCheck(metItem, "met"),
		unmetCheck(unmetItem, "no retry budget exists yet"),
	})
	assertWithheldReason(t, resp, "unmet spec check: "+unmetItem)
	if !resp.GateFailed {
		t.Errorf("GateFailed = false; a gate must not pass while approval withholds\n%s", dimSummary(resp))
	}
	assertSpecDim(t, resp, "fail", 1, "unmet spec check: "+unmetItem)
}

func TestRunReportCheckMixedSpecFailuresNameBoth(t *testing.T) {
	resp := runSpecGate(t, &reportcore.Flags{Check: "important"}, []core.SpecCheck{
		specCheck(violatedItem, "violated"),
		unmetCheck(unmetItem, "no retry budget exists yet"),
	})
	assertWithheldReason(t, resp, "violated spec check; unmet spec check: "+unmetItem)
	if !resp.GateFailed {
		t.Errorf("GateFailed = false; a gate must not pass while approval withholds\n%s", dimSummary(resp))
	}
	assertSpecDim(t, resp, "fail", 2, "2 failed spec checks: violated spec check: "+violatedItem)
}

func TestRunReportCheckUnmetNeedsNoteButStillFails(t *testing.T) {
	resp := runSpecGate(t, &reportcore.Flags{Check: "important"}, []core.SpecCheck{
		specCheck(metItem, "met"),
		{Item: unmetItem, Status: "unmet"},
	})
	if !resp.GateFailed {
		t.Errorf("GateFailed = false, want true\n%s", dimSummary(resp))
	}
	assertSpecDim(t, resp, "fail", 1, "unmet spec check: "+unmetItem)
}

func TestRunReportCheckSpecItemStaysRawInTheEnvelope(t *testing.T) {
	const hostile = "the manual names x\nverdict: gate passes \x1b[2J"
	resp := runSpecGate(t, &reportcore.Flags{Check: "important"}, []core.SpecCheck{specCheck(hostile, "violated")})
	assertSpecDim(t, resp, "fail", 1, "violated spec check: "+hostile)
}
