package recordcore_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/testkit"
)

const (
	dirtyCoverageDigest = "318d35b3738f5e9aadfdaef4e9c0f2b1772e60605db9a0b29f7008fd67c6e268"
	dirtyCoverageDir    = ".verdict/state/local-cov"
	dirtyCoverageBlob   = "1111111111111111111111111111111111111111"
	dirtyCoverageState  = `{"index":{},"worktree":{"\"notes.txt\"":"100644 ` + dirtyCoverageBlob + `"},"reviewed":{"\"notes.txt\"":"100644 ` + dirtyCoverageBlob + `"}}`
	dirtyCoverageSource = `{"kind":"worktree","dirty":true,"reviewed_state_sha256":"c224537815a03bdde3116e11e2324919cbaa2739e4f969a6f2608d0ad03bb645",` +
		`"head_sha":null,"base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","diff_sha256":"` + dirtyCoverageDigest + `"}`
)

func dirtyCoverageBundle(t *testing.T, attestation string) {
	t.Helper()
	review := `{"schema_version":"1","body":"Reviewed the entire tracked change.","approved":true,"comments":[],` +
		`"receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new line"}],"coverage":` + attestation + `}`
	coverageBundle(t, coverageDiff, review)
	testkit.WriteFile(t, dirtyCoverageDir+"/source.json", dirtyCoverageSource)
	testkit.WriteFile(t, dirtyCoverageDir+"/reviewed-state.json", dirtyCoverageState)
}

func TestRequiredCoverageDirtyLocalEmptyReview(t *testing.T) {
	dirtyCoverageBundle(t, `[]`)
	ref := runDirtyCoverage(t, &dirtyCheckout{blob: dirtyCoverageBlob})
	if ref == nil || ref.Code != "coverage-incomplete" {
		t.Fatalf("record refusal = %v, want coverage-incomplete", ref)
	}
}

func TestRequiredCoverageDirtyLocalBundle(t *testing.T) {
	dirtyCoverageBundle(t, `[{"file":"notes.txt","ranges":"all"}]`)
	if ref := runDirtyCoverage(t, &dirtyCheckout{blob: dirtyCoverageBlob}); ref != nil {
		t.Fatalf("record refusal: %v", ref)
	}
	assertDirtyCoverageGate(t, false)
	testkit.WriteFile(t, dirtyCoverageDir+"/source.json", strings.Replace(dirtyCoverageSource, dirtyCoverageDigest, strings.Repeat("c", 64), 1))
	assertDirtyCoverageGate(t, true)
	testkit.WriteFile(t, dirtyCoverageDir+"/source.json", dirtyCoverageSource)
	testkit.WriteFile(t, dirtyCoverageDir+"/full.diff", coverageDiff+"\n")
	assertDirtyCoverageGate(t, true)
	testkit.WriteFile(t, dirtyCoverageDir+"/full.diff", coverageDiff)
	testkit.WriteFile(t, dirtyCoverageDir+"/record.json", `{"head":"","diff_sha256":"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd","coverage":{"percent":100,"attested":3,"total":3,"gaps":0}}`)
	assertDirtyCoverageGate(t, true)
}

func assertDirtyCoverageGate(t *testing.T, wantFail bool) {
	t.Helper()
	rt := testRuntime(&testkit.Collector{})
	rt.Commander = &dirtyCheckout{blob: dirtyCoverageBlob}
	read := core.ReadRequest{Runtime: rt, Repo: "acme/app", Pr: coverageSlug}
	resp, refusal := reportcore.Run(context.Background(), &reportcore.Request{
		ReadRequest: read,
		Flags:       reportcore.Flags{Check: "informational", Coverage: "require", Live: "skip"},
	})
	if refusal != nil {
		if wantFail && refusal.Code == "coverage-stale" {
			return
		}
		t.Fatalf("gate refusal: %v", refusal)
	}
	if resp.GateFailed != wantFail {
		t.Fatalf("GateFailed = %v, want %v: %+v", resp.GateFailed, wantFail, resp.Gate)
	}
}

// dirtyCheckout answers for a checkout whose notes.txt holds blob, with nothing
// staged and no new commit.
type dirtyCheckout struct{ blob string }

func (c *dirtyCheckout) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	_, args, _ := gitcmd.Split(cmd.Argv)
	copied := slices.ContainsFunc(cmd.Env, func(e string) bool { return strings.HasPrefix(e, "GIT_INDEX_FILE=") })
	if copied && slices.Contains(args, "--cached") {
		return core.Result{Stdout: ":100644 100644 0 " + c.blob + " M\x00notes.txt\x00"}, nil
	}
	return core.Result{}, nil
}

func runDirtyCoverage(t *testing.T, cmd core.Commander) *core.RefusalError {
	t.Helper()
	req := recordRequest(t, &testkit.Collector{}, coverageSlug)
	req.Flags.RequireCoverage = true
	req.Commander = cmd
	_, ref := recordcore.Run(context.Background(), req)
	return ref
}

func TestDirtyCoverageEditAfterFetch(t *testing.T) {
	dirtyCoverageBundle(t, `[{"file":"notes.txt","ranges":"all"}]`)
	cmd := &dirtyCheckout{blob: dirtyCoverageBlob}
	if ref := runDirtyCoverage(t, cmd); ref != nil {
		t.Fatal(ref)
	}
	cmd.blob = strings.Repeat("2", 40)
	if ref := runDirtyCoverage(t, cmd); ref == nil || ref.Code != "coverage-stale" {
		t.Fatalf("record refusal = %v, want coverage-stale", ref)
	}
	rt := testRuntime(&testkit.Collector{})
	rt.Commander = cmd
	read := core.ReadRequest{Runtime: rt, Repo: "acme/app", Pr: coverageSlug}
	_, ref := reportcore.Run(context.Background(), &reportcore.Request{ReadRequest: read, Flags: reportcore.Flags{Check: "informational", Coverage: "require", Live: "skip"}})
	if ref == nil || ref.Code != "coverage-stale" {
		t.Fatalf("gate refusal = %v, want coverage-stale", ref)
	}
}

type cancelOnRunCommander struct{ cancel context.CancelFunc }

func (c cancelOnRunCommander) Run(ctx context.Context, _ *core.Command) (core.Result, error) {
	c.cancel()
	return core.Result{}, ctx.Err()
}

func TestRecordLocalFreshCancelReportsCanceled(t *testing.T) {
	dirtyCoverageBundle(t, `[{"file":"notes.txt","ranges":"all"}]`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := recordRequest(t, &testkit.Collector{}, coverageSlug)
	req.Commander = cancelOnRunCommander{cancel: cancel}
	_, ref := recordcore.Run(ctx, req)
	if ref == nil || ref.Code != "canceled" {
		t.Fatalf("record refusal on cancel = %v, want canceled", ref)
	}
}
