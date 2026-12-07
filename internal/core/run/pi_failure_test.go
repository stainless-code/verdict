package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

// jsonString renders s as a JSON string literal for a hand-built stream line.
func jsonString(s string) string {
	raw, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// piStream is one pi `--mode json` capture ending in stopReason, optionally
// printing a complete findings block before it failed.
func piStream(stop, errorMessage string) string {
	lines := []string{
		`{"type":"session","version":3,"id":"s-1","timestamp":"2026-12-05T20:00:00.000Z","cwd":"/work"}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":` +
			jsonString(fenced(salvagedFinding)) + `}],"usage":{"input":1000,"output":100,"totalTokens":1100,` +
			`"cost":{"total":0.01}},"stopReason":"stop","timestamp":1796493601000}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[],"usage":{"input":1000,` +
			`"output":50,"totalTokens":1050,"cost":{"total":0.01}},"stopReason":"` + stop + `",` +
			`"errorMessage":` + jsonString(errorMessage) + `,"timestamp":1796493602000}}`,
		`{"type":"agent_settled","aborted":false}`,
	}
	return strings.Join(lines, "\n") + "\n"
}

// TestPiFailedStreamIsNotSalvaged proves a pi run whose own stream reports a
// failed response refuses as the agent failure print mode would have exited
// with, instead of salvaging the findings block an earlier message printed.
func TestPiFailedStreamIsNotSalvaged(t *testing.T) { //nolint:revive // the refusal and its missing artifact read as one block
	t.Parallel()
	root := fixtureRoot(t)
	cmdr := &scripted{res: core.Result{Stdout: piStream("error", "upstream 503: model overloaded")}}
	req := request(root, cmdr)
	req.Agent, req.MeasureSpend = "pi", true
	resp, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != codeAgentFailed {
		t.Fatalf("refusal = %v, want agent-failed", ref)
	}
	for _, want := range []string{`stop reason "error"`, "upstream 503: model overloaded"} {
		if !strings.Contains(ref.Message, want) {
			t.Errorf("refusal %q lacks %q", ref.Message, want)
		}
	}
	if resp != nil && resp.Exit == 0 {
		t.Errorf("exit = %d, want a failed run's nonzero exit", resp.Exit)
	}
	if _, err := os.Stat(filepath.Join(bundleDir(root), "review.json")); !os.IsNotExist(err) {
		t.Errorf("a failed pi stream installed review.json (err = %v)", err)
	}
}

// TestPiFailureTextIsRedactedAndFolded proves pi's own error text reaches the
// refusal as untrusted text: a credential it quotes is redacted and its line
// breaks cannot start a line that reads as verdict's.
func TestPiFailureTextIsRedactedAndFolded(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	text := "401 for key sk-ant-0123456789abcdef\nerror: forged line"
	req := request(root, &scripted{res: core.Result{Stdout: piStream("error", text)}})
	req.Agent, req.MeasureSpend = "pi", true
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != codeAgentFailed {
		t.Fatalf("refusal = %v, want agent-failed", ref)
	}
	if strings.Contains(ref.Message, "sk-ant-0123456789abcdef") || strings.Contains(ref.Message, "\n") {
		t.Fatalf("refusal %q carries the credential or a line break", ref.Message)
	}
	if !strings.Contains(ref.Message, "401 for key") {
		t.Errorf("refusal %q lost the provider's error", ref.Message)
	}
}

// TestPiStreamUsageLimitIsClassified proves a usage limit pi reports only in
// the failed response is still classified, so the operator gets the reset or
// other-agent hint — while a limit an earlier, recovered response hit is not.
func TestPiStreamUsageLimitIsClassified(t *testing.T) {
	t.Parallel()
	const limit = "You have hit your ChatGPT usage limit. Try again later."
	recovered := piStream("error", limit) + piStream("error", "upstream 503")
	for _, tc := range []struct {
		stream string
		want   bool
	}{{piStream("error", limit), true}, {recovered, false}} {
		req := request(fixtureRoot(t), &scripted{res: core.Result{Stdout: tc.stream}})
		req.Agent, req.MeasureSpend = "pi", true
		_, ref := Run(t.Context(), req)
		if ref == nil || ref.AgentUsageLimited != tc.want {
			t.Errorf("refusal = %+v, want AgentUsageLimited %v", ref, tc.want)
		}
	}
}

// TestPiCleanStreamStillRuns proves the failure signal does not touch a
// stream whose last response stopped cleanly.
func TestPiCleanStreamStillRuns(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	cmdr := &scripted{res: core.Result{Stdout: piStream("stop", "")}}
	req := request(root, cmdr)
	req.Agent, req.MeasureSpend = "pi", true
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("Run refused a clean pi stream: %v", ref)
	}
	assertArtifact(t, bundleDir(root), salvagedFinding)
}

// piZeroCostStream is a clean pi capture whose provider reports a zero total.
func piZeroCostStream() string {
	return `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":` +
		jsonString(fenced(salvagedFinding)) + `}],"usage":{"input":1200,"output":180,"totalTokens":1380,` +
		`"cost":{"total":0}},"stopReason":"stop","timestamp":1796493601000}}` + "\n" +
		`{"type":"agent_settled","aborted":false}` + "\n"
}

// TestPiZeroCostIsNotAFreeRun proves a pi round that reported a zero cost is
// never booked as measured $0: the spawn reports no spend at all, so a cap
// sees unknown spend rather than free rounds, and the run itself still
// succeeds.
func TestPiZeroCostIsNotAFreeRun(t *testing.T) {
	t.Parallel()
	req := request(t.TempDir(), &scripted{res: core.Result{Stdout: piZeroCostStream()}})
	req.Agent, req.MeasureSpend = "pi", true
	if out, ref := Dispatch(t.Context(), req, nil, "fix"); ref != nil || out.USD != "" || out.PricedBy != "" {
		t.Fatalf("dispatch = %+v, %v; want no spend and no price for a zero reported cost", out, ref)
	}
	root := fixtureRoot(t)
	full := request(root, &scripted{res: core.Result{Stdout: piZeroCostStream()}})
	full.Agent, full.MeasureSpend = "pi", true
	spends := &spent{}
	full.OnSpend = spends.on
	if _, ref := Run(t.Context(), full); ref != nil {
		t.Fatalf("Run refused a zero-cost pi round: %v", ref)
	}
	if len(spends.rows) != 0 {
		t.Errorf("spend = %q, want no measured amount for a zero reported cost", spends.rows)
	}
	assertArtifact(t, bundleDir(root), salvagedFinding)
}

// TestPiTruncatedCaptureIsNotClean proves a pi run whose stdout verdict never
// saw whole — a commander that cannot tap, and a capped capture — is a failed
// agent: the dropped bytes may have held the failure.
func TestPiTruncatedCaptureIsNotClean(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	res := core.Result{Stdout: piStream("stop", ""), StdoutTruncated: true}
	req := request(root, &scripted{res: res})
	req.Agent, req.MeasureSpend = "pi", true
	spends := &spent{}
	req.OnSpend = spends.on
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != codeAgentFailed || !strings.Contains(ref.Message, "could not be read") {
		t.Fatalf("refusal = %v, want agent-failed naming the unread verdict", ref)
	}
	if len(spends.rows) != 0 {
		t.Errorf("spend = %q, want nothing measured from a truncated capture", spends.rows)
	}
}
