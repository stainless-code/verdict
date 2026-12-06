package agentusage

import (
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/spend"
)

// TestPiZeroCostIsUnmeasured proves a pi stream whose reported cost is zero
// prices nothing: a provider that bills without publishing rates reports a
// zero total, and a zero booked as measured spend is free under a cap.
func TestPiZeroCostIsUnmeasured(t *testing.T) {
	t.Parallel()
	if got, ok := Measure(pricedCapture(agentcatalog.UsagePiJSON, fixture(t, "pi-zero-cost.jsonl")), ""); ok {
		t.Fatalf("Measure = %+v, %v; want no measurement for a zero reported cost", got, ok)
	}
}

// TestPiStreamFailureReportsTheRunFailed proves pi's own stream names a run
// that failed, which its JSON mode does not turn into a nonzero exit status.
func TestPiStreamFailureReportsTheRunFailed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		file, want string
		failed     bool
	}{
		{file: "pi.jsonl"},
		{file: "pi-zero-cost.jsonl"},
		{file: "pi-failed.jsonl", failed: true, want: `stop reason "error"`},
		{file: "pi-aborted.jsonl", failed: true, want: "pi settled the run aborted"},
		{file: "pi-length.jsonl", failed: true, want: `stop reason "length"`},
	} {
		reason, failed := Failure(Capture(agentcatalog.UsagePiJSON, fixture(t, tc.file)))
		if failed != tc.failed || !contains(reason, tc.want) {
			t.Errorf("%s: Failure = %q, %v; want failed=%v naming %q", tc.file, reason, failed, tc.failed, tc.want)
		}
	}
	if reason, failed := Failure(Capture(agentcatalog.UsageClaudeJSON, fixture(t, "claude-success.out"))); failed {
		t.Errorf("a claude result reported a pi stream failure: %q", reason)
	}
}

// TestPiCountsItsCompactionCall proves the per-message sum includes the
// summarization call pi bills separately.
func TestPiCountsItsCompactionCall(t *testing.T) {
	t.Parallel()
	got, ok := Measure(pricedCapture(agentcatalog.UsagePiJSON, fixture(t, "pi-compaction.jsonl")), "")
	if !ok || got.USD != "0.15" || got.PricedBy != spend.PricedMeasured {
		t.Fatalf("Measure = %+v, %v; want 0.15 measured for the message plus its compaction", got, ok)
	}
}

func contains(s, sub string) bool {
	for i := 0; sub == "" || i+len(sub) <= len(s); i++ {
		if sub == "" || s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
