package reportcore_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/jq"
)

// TestReportSaysWhatThePatchOutcomeIsWorth pins data.patch.verifyStatus:
// patch.json keeps a verifyExit of 0 after the graded content moved, and the
// report says stale, never a pass. The key is verdict's: a hand-written one
// does not survive.
func TestReportSaysWhatThePatchOutcomeIsWorth(t *testing.T) {
	const (
		graded = "1111111111111111111111111111111111111111"
		other  = "2222222222222222222222222222222222222222"
		patch  = `{"verifyCmd":"npm test","verifyExit":0,"verifyStatus":"fresh-pass"}`
		forB   = `{"verifyCmd":"npm test","verifyExit":0,"findingSig":"d2222222"}`
		forC   = `{"verifyCmd":"npm test","verifyExit":0,"findingSig":"c1111111"}`
	)
	// sigged is a passing receipt recorded for finding c1111111.
	sigged := `{"schema_version":"2","command":"npm test","sig":"c1111111","tree":"` + graded +
		`","at":"2026-01-01T00:00:00Z","exit":0,"timed_out":false}`
	receipt := func(command, tree, exit string) string {
		return `{"schema_version":"2","command":"` + command + `","tree":"` + tree +
			`","at":"2026-01-01T00:00:00Z","exit":` + exit + `,"timed_out":false}`
	}
	for _, tc := range []struct {
		name, patch, receipt, want, warn string
	}{
		{name: "current", patch: patch, receipt: receipt("npm test", graded, "0"), want: "fresh-pass"},
		{
			name: "moved", patch: patch, receipt: receipt("npm test", other, "0"), want: "stale",
			warn: "patch.json's verify outcome is stale (it ran on content tree 2222222, and the bundle grades 1111111)" +
				" — not a pass; run verdict verify on the graded content",
		},
		{name: "failed", patch: patch, receipt: receipt("npm test", graded, "1"), want: "fail"},
		{
			name: "no-receipt", patch: patch, want: "unproven",
			warn: "patch.json's verify outcome is unproven (no readable verify receipt backs it)" +
				" — not a pass; run verdict verify on the graded content",
		},
		{
			name: "other-command", patch: patch, receipt: receipt("true", graded, "0"), want: "unproven",
			warn: "patch.json's verify outcome is unproven (the verify receipt ran another command)" +
				" — not a pass; run verdict verify on the graded content",
		},
		{name: "never-verified", patch: `{"verifyCmd":"npm test","verifyStatus":"fresh-pass"}`},
		{name: "same-finding", patch: forC, receipt: sigged, want: "fresh-pass"},
		{
			name: "other-finding", patch: forB, receipt: sigged, want: "unproven",
			warn: "patch.json's verify outcome is unproven (the verify receipt is for finding c1111111)" +
				" — not a pass; run verdict verify on the graded content",
		},
		{
			name: "finding-no-longer-named", patch: patch, receipt: sigged, want: "unproven",
			warn: "patch.json's verify outcome is unproven (the verify receipt is for finding c1111111)" +
				" — not a pass; run verdict verify on the graded content",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := reportLocalPatch(t, graded, tc.patch, tc.receipt)
			requireVerifyStatus(t, resp.Data.Patch, tc.want)
			requirePatchWarning(t, resp.Warnings, tc.warn)
		})
	}
}

// requireVerifyStatus checks the reported patch's status, "" for none.
func requireVerifyStatus(t *testing.T, patch any, want string) {
	t.Helper()
	got, ok := patch.(*jq.Obj)
	if !ok {
		t.Fatalf("data.patch = %T", patch)
	}
	if status, _ := got.Get("verifyStatus"); jq.StrOf(status) != want {
		t.Errorf("verifyStatus = %v, want %q", status, want)
	}
}

// reportLocalPatch reports a local bundle grading tree graded, holding patch
// and, unless empty, receipt.
func reportLocalPatch(t *testing.T, graded, patch, receipt string) *reportcore.Response {
	t.Helper()
	req := fixture(t, "[]")
	req.Pr = "local-p"
	writeFile(t, ".verdict/state/local-p/findings.json",
		"["+openFinding+","+strings.Replace(openFinding, "c111111111111111111111111111111111111111",
			"d222222222222222222222222222222222222222", 1)+"]")
	writeFile(t, ".verdict/state/local-p/source.json", `{"content_tree":"`+graded+`"}`)
	writeFile(t, ".verdict/state/local-p/patch.json", patch)
	if receipt != "" {
		writeFile(t, ".verdict/state/local-p/verify-receipt.json", receipt)
	}
	resp, ref := reportcore.Run(context.Background(), &reportcore.Request{
		ReadRequest: req, Flags: reportcore.Flags{Live: "skip"},
	})
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	return resp
}

// requirePatchWarning checks the patch.json warning: want, or none when empty.
func requirePatchWarning(t *testing.T, warnings []string, want string) {
	t.Helper()
	var got []string
	for _, w := range warnings {
		if strings.HasPrefix(w, "patch.json's") {
			got = append(got, w)
		}
	}
	if strings.Join(got, "\n") != want {
		t.Errorf("patch.json warnings = %q, want %q", got, want)
	}
}

// cancelingGit ends the context while the graded tree is being read.
type cancelingGit struct{ cancel context.CancelFunc }

func (g cancelingGit) Run(ctx context.Context, _ *core.Command) (core.Result, error) {
	g.cancel()
	return core.Result{}, context.Cause(ctx)
}

// TestReportCanceledDuringTheTreeReadRefuses: a context that ends while the
// graded commit's tree is read stops the report; it is not a report with an
// unproven outcome.
func TestReportCanceledDuringTheTreeReadRefuses(t *testing.T) {
	req := fixture(t, "[]")
	writeFile(t, ".verdict/state/5101/patch.json", `{"verifyCmd":"npm test","verifyExit":0}`)
	writeFile(t, ".verdict/state/5101/verify-receipt.json",
		`{"schema_version":"2","command":"npm test","tree":"1111111","at":"2026-01-01T00:00:00Z",`+
			`"exit":0,"timed_out":false}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req.Commander = cancelingGit{cancel: cancel}
	resp, ref := reportcore.Run(ctx, &reportcore.Request{ReadRequest: req, Flags: reportcore.Flags{Live: "skip"}})
	if ref == nil || ref.Code != "canceled" {
		t.Errorf("response %v, refusal %v, want canceled", resp != nil, ref)
	}
}
