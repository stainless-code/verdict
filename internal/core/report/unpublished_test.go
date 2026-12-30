package reportcore_test

import (
	"context"
	"strings"
	"testing"

	reportcore "github.com/stainless-code/verdict/internal/core/report"
)

const (
	sigTraced   = "a111111111111111111111111111111111111111"
	sigWalked   = "b222222222222222222222222222222222222222"
	sigNullRung = "c333333333333333333333333333333333333333"
	sigUntagged = "d444444444444444444444444444444444444444"
)

var (
	liveSkipDim     = wantDim{"live_threads", "skip", "live recheck skipped (--live skip)"}
	specPassDim     = wantDim{"spec", "pass", "no violated spec check"}
	evidencePassDim = wantDim{
		"evidence", "pass",
		"evidence checks satisfied (0 quotes verified, 0/0 hunks receipted, 0/0 spec items checked)",
	}
)

func unpublishedFinding(sig, severity, rigor, line string) string {
	return `{"kind":"inline","path":"notes.txt","side":"RIGHT","line":` + line + `,` +
		`"anchored":true,"body":"Usable body here with enough substance.","suggestion":null,` +
		`"inBounds":true,"rigor":` + rigor + `,"severity":` + severity + `,"category":"logic",` +
		`"sig":"` + sig + `","sig_version":"1",` +
		`"firstSeen":"aaaaaaa","lastSeen":"aaaaaaa","status":"open",` +
		`"rationale":"","history":[]}`
}

func unpublishedRun(t *testing.T, store string, flags *reportcore.Flags) *reportcore.Response {
	t.Helper()
	req := fixture(t, store)
	flags.Live = "skip"
	resp, ref := reportcore.Run(context.Background(), &reportcore.Request{ReadRequest: req, Flags: *flags})
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	return resp
}

func assertDimensions(t *testing.T, resp *reportcore.Response, wantFail bool, want []wantDim) {
	t.Helper()
	if resp.Gate == nil {
		t.Fatal("run composed no gate")
	}
	if len(resp.Gate.Dimensions) != len(want) {
		t.Fatalf("dimensions = %s, want %+v", dimSummary(resp), want)
	}
	for i, w := range want {
		got := resp.Gate.Dimensions[i]
		if got.ID != w.id || got.Status != w.status || got.Detail != w.detail {
			t.Errorf("dimension %d = %+v, want %+v", i, got, w)
		}
	}
	if resp.GateFailed != wantFail {
		t.Errorf("GateFailed = %v, want %v", resp.GateFailed, wantFail)
	}
}

func TestReportUnpublishedTierNeverGates(t *testing.T) {
	store := "[" + unpublishedFinding(sigUntagged, "null", `"walked"`, "2") + "]"
	resp := unpublishedRun(t, store, &reportcore.Flags{Check: "critical"})
	want := []wantDim{{"findings", "pass", "no open findings at-or-above critical"}, liveSkipDim, specPassDim, evidencePassDim}
	assertDimensions(t, resp, false, want)
	if len(resp.Data.Items) != 1 || resp.Data.Items[0].Sig != sigUntagged {
		t.Errorf("items = %+v, want the untagged finding still ranked", resp.Data.Items)
	}
}

func TestReportUnpublishedRungNeverGates(t *testing.T) {
	tests := []struct {
		name     string
		rigor    string
		category string
		want     wantDim
		wantFail bool
	}{
		{
			name: "unknown-rung-in-category", rigor: `"traced"`, category: "logic",
			want: wantDim{"findings", "pass", "no open findings at-or-above critical in logic"},
		},
		{
			name: "null-rigor-in-category", rigor: "null", category: "logic",
			want: wantDim{"findings", "pass", "no open findings at-or-above critical in logic"},
		},
		{
			name: "null-rigor-baseline-still-gates", rigor: "null", wantFail: true,
			want: wantDim{"findings", "fail", "1 open finding(s) at-or-above critical: notes.txt:2 (a1111111)"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := "[" + unpublishedFinding(sigTraced, `"critical"`, tc.rigor, "2") + "]"
			resp := unpublishedRun(t, store, &reportcore.Flags{Check: "critical", Category: tc.category})
			assertDimensions(t, resp, tc.wantFail, []wantDim{tc.want, liveSkipDim, specPassDim, evidencePassDim})
		})
	}
}

func TestReportRanksUnpublishedValues(t *testing.T) {
	store := "[" + strings.Join([]string{
		unpublishedFinding(sigNullRung, `"critical"`, "null", "4"),
		unpublishedFinding(sigUntagged, "null", `"walked"`, "5"),
		unpublishedFinding(sigWalked, `"critical"`, `"walked"`, "3"),
		unpublishedFinding(sigTraced, `"critical"`, `"traced"`, "2"),
	}, ",") + "]"
	resp := unpublishedRun(t, store, &reportcore.Flags{})
	want := []struct {
		sig  string
		rank int
	}{
		{sigTraced, 1},
		{sigWalked, 2},
		{sigNullRung, 3},
		{sigUntagged, 4},
	}
	if len(resp.Data.Items) != len(want) {
		t.Fatalf("items = %d, want %d", len(resp.Data.Items), len(want))
	}
	for i, w := range want {
		if got := resp.Data.Items[i].Sig; got != w.sig {
			t.Errorf("item %d sig = %s, want %s", i, got, w.sig)
		}
		if got := resp.Data.Items[i].Rank; got != w.rank {
			t.Errorf("item %d rank = %d, want %d", i, got, w.rank)
		}
	}
}

func TestReportBasisDefaultsNullRigor(t *testing.T) {
	store := "[" + unpublishedFinding(sigNullRung, `"critical"`, "null", "2") + "]"
	resp := unpublishedRun(t, store, &reportcore.Flags{Output: "out.md"})
	if resp.Output == nil {
		t.Fatal("no output artifact returned")
	}
	want := "> Basis: 0 reproduced · 0 ran · 0 walked · 1 pointed · 0 said · 0 rules cited · 0 verified fixes"
	for line := range strings.SplitSeq(string(resp.Output.Content), "\n") {
		if line == want {
			return
		}
	}
	t.Errorf("output has no %q line:\n%s", want, resp.Output.Content)
}
