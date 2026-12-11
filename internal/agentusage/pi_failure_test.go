package agentusage

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/spend"
)

func TestPiZeroCostIsUnmeasured(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"pi-zero-cost.jsonl", "pi-mixed-zero-cost.jsonl"} {
		if got, ok := Measure(pricedCapture(agentcatalog.UsagePiJSON, fixture(t, file)), ""); ok {
			t.Errorf("%s: Measure = %+v, %v; want no measurement while one call is unpriced", file, got, ok)
		}
	}
}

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
		reason, _, failed := Failure(Capture(agentcatalog.UsagePiJSON, fixture(t, tc.file)))
		if failed != tc.failed || !strings.Contains(reason, tc.want) {
			t.Errorf("%s: Failure = %q, %v; want failed=%v naming %q", tc.file, reason, failed, tc.failed, tc.want)
		}
	}
	if reason, _, failed := Failure(Capture(agentcatalog.UsageClaudeJSON, fixture(t, "claude-success.out"))); failed {
		t.Errorf("a claude result reported a pi stream failure: %q", reason)
	}
}

func TestPiFailureSurvivesAnOversizeRecord(t *testing.T) {
	t.Parallel()
	huge := strings.Repeat("x", maxLineBytes)
	failed := string(fixture(t, "pi-failed.jsonl"))
	clean := string(fixture(t, "pi.jsonl"))
	message := func(role, stop string) string {
		return `{"type":"message_end","message":{"role":"` + role + `","content":[{"type":"text","text":"` +
			huge + `"}],"stopReason":"` + stop + `"}}`
	}
	for _, tc := range []struct{ name, stream, want string }{
		{
			name:   "failed response then an oversize agent_end",
			stream: failed + `{"type":"agent_end","messages":"` + huge + `"}` + "\n",
			want:   `stop reason "error"`,
		},
		{name: "unreadable terminal response", stream: clean + message("assistant", "error") + "\n", want: "could not be read"},
		{
			name: "terminal response cut short", stream: clean + `{"type":"message_end","message":{"role":"assistant"`,
			want: "could not be read",
		},
		{name: "unterminated failed response", stream: clean + `{"type":"message_end","message":{"role":"assistant",` +
			`"content":[],"stopReason":"error"}}`, want: `stop reason "error"`},
		{name: "cut inside the type", stream: clean + `{"type":"message_`, want: "could not be read"},
		{name: "cut before the type", stream: clean + `{"ty` + "\n", want: "could not be read"},
		{
			name: "cut record spelled with spaces", stream: clean + `{"type": "agent_settled", "abor`,
			want: "could not be read",
		},
		{name: "oversize plain text line", stream: clean + huge + "x\n"},
		{name: "oversize tool result", stream: clean + message("toolResult", "") + "\n"},
		{name: "oversize response then a clean one", stream: message("assistant", "stop") + "\n" +
			`{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"stop"}}` + "\n"},
	} {
		reason, _, failed := Failure(Capture(agentcatalog.UsagePiJSON, []byte(tc.stream)))
		if failed != (tc.want != "") || !strings.Contains(reason, tc.want) {
			t.Errorf("%s: Failure = %.80q, %v; want %q", tc.name, reason, failed, tc.want)
		}
	}
}

func TestPiCountsItsCompactionCall(t *testing.T) {
	t.Parallel()
	got, ok := Measure(pricedCapture(agentcatalog.UsagePiJSON, fixture(t, "pi-compaction.jsonl")), "")
	if !ok || got.USD != "0.15" || got.PricedBy != spend.PricedMeasured {
		t.Fatalf("Measure = %+v, %v; want 0.15 measured for the message plus its compaction", got, ok)
	}
}
