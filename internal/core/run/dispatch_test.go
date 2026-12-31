package run

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/spend"
)

func TestDispatchSpawnsTheDirectiveWithoutTheReviewRestriction(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cmdr := &scripted{}
	out, ref := Dispatch(t.Context(), request(root, cmdr), nil, "fix the open findings")
	argv, ran := out.Argv, out.Ran
	if ref != nil || !ran {
		t.Fatalf("dispatch ran=%v refused=%v, want a started process", ran, ref)
	}
	want := []string{"claude", "-p", "fix the open findings"}
	if !slices.Equal(argv, want) || cmdr.cmd == nil || !slices.Equal(cmdr.cmd.Argv, want) {
		t.Fatalf("argv = %q, spawned %v, want %q", argv, cmdr.cmd, want)
	}
	if cmdr.cmd.Dir != root {
		t.Errorf("dir = %q, want the checkout %q", cmdr.cmd.Dir, root)
	}
}

func TestDispatchReportsRunsOwnRefusals(t *testing.T) {
	t.Parallel()
	const left = "claude exited but left processes running that verdict could not end, " +
		"so what it wrote may still change — end them, then run again"
	cases := []struct {
		name, code string
		msg        string
		res        core.Result
	}{
		{name: "left processes nobody could end", res: core.Result{TimedOut: true, Decoy: true, Unended: true}, code: codeAgentFailed, msg: left},
		{
			name: "failed by itself and left processes", res: core.Result{TimedOut: true, Decoy: true, ExitCode: 7},
			code: codeAgentFailed, msg: "claude exited 7",
		},
		{name: "failed", res: core.Result{ExitCode: 7}, code: codeAgentFailed, msg: "claude exited 7"},
		{
			name: "ran out of time",
			res:  core.Result{TimedOut: true, ExitCode: -1},
			code: codeAgentTimeout,
			msg:  "claude ran past the 300s watchdog and was killed (raise --timeout)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, ref := Dispatch(t.Context(), request(t.TempDir(), &scripted{res: tc.res}), nil, "fix")
			ran := out.Ran
			if ref == nil || ref.Code != tc.code || ref.Message != tc.msg || !ran {
				t.Fatalf("ref = %v ran=%v, want %s %q from a process that started", ref, ran, tc.code, tc.msg)
			}
		})
	}
}

func TestDispatchOverALeftProcessSaysSo(t *testing.T) {
	t.Parallel()
	req := request(t.TempDir(), &scripted{res: core.Result{TimedOut: true, Decoy: true}})
	var said collector
	req.Progress = &said
	_, ref := Dispatch(t.Context(), req, nil, "fix")
	const want = "claude left processes running when it exited; verdict ended them and judges what claude wrote until then"
	if ref != nil || !slices.Contains(said.warns, want) {
		t.Errorf("ref = %v, warnings = %q; want a finished run that warns", ref, said.warns)
	}
}

func TestDispatchPrintResolvesAgentsWithoutSpawning(t *testing.T) {
	t.Parallel()
	cmdr := &scripted{}
	req := request(t.TempDir(), cmdr)
	req.Print = true
	req.Agent = "mine"
	agents := []config.PersonalAgent{{Name: "mine", Binary: "my-agent", Args: []string{"--yes"}}}
	out, ref := Dispatch(t.Context(), req, agents, "fix")
	argv := out.Argv
	if ref != nil {
		t.Fatalf("print refused: %v", ref)
	}
	if want := []string{"my-agent", "--yes", "fix"}; !slices.Equal(argv, want) {
		t.Errorf("argv = %q, want %q", argv, want)
	}
	if cmdr.calls != 0 {
		t.Errorf("print spawned %d processes", cmdr.calls)
	}
	req.Agent = "nobody"
	if _, ref := Dispatch(t.Context(), req, agents, "fix"); ref == nil || ref.Code != codeUnknownAgent {
		t.Fatalf("unknown agent = %v, want %s", ref, codeUnknownAgent)
	}
}

func TestAuthorizeSpawnBindsTheMonthlyCeiling(t *testing.T) {
	t.Parallel()
	root, dir, _ := setupMonthlyBundle(t, "3", `[{"at":"2026-05-01T12:00:00Z","projected_usd":3.5,"execution_id":"mtd-1"}]`)
	req := request(root, &scripted{})
	req.Now = mayNow
	if _, ref := AuthorizeSpawn(t.Context(), req, dir, "loop-a-review", ""); ref == nil || ref.Code != "spend-capped" {
		t.Fatalf("captured ceiling = %v, want spend-capped", ref)
	}

	fresh := spawnBundle(t, root)
	personal := request(root, &scripted{})
	personal.Now = mayNow
	personal.SpendPolicy = &spend.Policy{MonthlyCap: "3"}
	if _, ref := AuthorizeSpawn(t.Context(), personal, fresh, "loop-b-review", ""); ref == nil || ref.Code != "spend-capped" {
		t.Fatalf("personal ceiling = %v, want spend-capped", ref)
	}
	personal.SpendPolicy = &spend.Policy{MonthlyCap: "10"}
	if _, ref := AuthorizeSpawn(t.Context(), personal, fresh, "loop-b-fix", ""); ref != nil {
		t.Fatalf("under the ceiling = %v, want nil", ref)
	}
}

func mayNow() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) }

func spawnBundle(t *testing.T, root string) string {
	t.Helper()
	dir := filepath.Join(root, ".verdict", "state", "local-loop-x-1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAuthorizeSpawnCountsTheSpawnAsUnknownUntilPriced(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := spawnBundle(t, root)
	req := request(root, &scripted{})
	req.Now = mayNow
	if _, ref := AuthorizeSpawn(t.Context(), req, dir, "loop-x-1-fix", ""); ref != nil {
		t.Fatalf("admit = %v", ref)
	}
	state := filepath.Join(root, ".verdict", "state")
	if mtd := spend.AggregateMTD(state, mayNow()); mtd.UnknownCount != 1 || mtd.KnownUSD != "" {
		t.Fatalf("after admission MTD = %+v, want one unknown spawn", mtd)
	}
	if _, ref := PriceSpawn(t.Context(), req, dir, "loop-x-1-fix", "0.4", "agent"); ref != nil {
		t.Fatalf("price = %v", ref)
	}
	if mtd := spend.AggregateMTD(state, mayNow()); mtd.UnknownCount != 0 || mtd.KnownUSD != "0.4" {
		t.Fatalf("after pricing MTD = %+v, want 0.4 known", mtd)
	}
}

func TestSpawnReceiptsAloneCountTheirBundle(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := spawnBundle(t, root)
	if err := os.WriteFile(filepath.Join(dir, "cost.json"),
		[]byte(`{"at":"2026-05-15T12:00:00Z","est_usd":0.5}`), 0o600); err != nil {
		t.Fatal(err)
	}
	req := request(root, &scripted{})
	req.Now = func() time.Time { return mayNow().Add(500 * time.Millisecond) }
	admitAll(t, req, dir, "opus", "loop-x-1-review-1", "loop-x-1-fix")
	if _, ref := PriceSpawn(t.Context(), req, dir, "loop-x-1-review-1", "0.2", spend.PricedMeasured); ref != nil {
		t.Fatal(ref)
	}
	state := filepath.Join(root, ".verdict", "state")
	if mtd := spend.AggregateMTD(state, mayNow()); mtd.KnownUSD != "0.2" || mtd.UnknownCount != 1 {
		t.Fatalf("MTD = %+v, want the measured 0.2 and the unknown fix, never the self-reported 0.5", mtd)
	}
	assertLedgerHas(t, dir, `"at": "2026-05-15T12:00:00Z"`, `"model": "opus"`)
}

func assertLedgerHas(t *testing.T, dir string, fragments ...string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "budget.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fragments {
		if !strings.Contains(string(raw), f) {
			t.Errorf("budget.json = %s, want %s", raw, f)
		}
	}
}

func TestAuthorizeSpawnRequiresAKnownEstimateWithoutACeiling(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := spawnBundle(t, root)
	req := request(root, &scripted{})
	req.Now = mayNow
	req.SpendPolicy = &spend.Policy{RequireKnown: true}
	if _, ref := AuthorizeSpawn(t.Context(), req, dir, "loop-x-1-review-1", ""); ref == nil || ref.Code != "budget-unknown" {
		t.Fatalf("admit = %v, want budget-unknown", ref)
	}
	if _, err := os.Stat(filepath.Join(dir, "budget.json")); err == nil {
		t.Error("a refused spawn left a receipt")
	}
}

func TestAuthorizeSpawnCancelIsCanceled(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := spawnBundle(t, root)
	req := request(root, &scripted{})
	req.Now = mayNow
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, ref := AuthorizeSpawn(ctx, req, dir, "loop-x-1-review-1", ""); ref == nil || ref.Code != codeCanceled {
		t.Fatalf("admit = %v, want canceled", ref)
	}
}

func TestMonthlyCeilingSeesLoopSpawns(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := spawnBundle(t, root)
	req := request(root, &scripted{})
	req.Now = mayNow
	req.SpendPolicy = &spend.Policy{MonthlyCap: "1"}
	for _, id := range []string{"loop-x-1-review", "loop-x-1-fix"} {
		if _, ref := AuthorizeSpawn(t.Context(), req, dir, id, ""); ref != nil {
			t.Fatalf("admit %s = %v", id, ref)
		}
		if _, ref := PriceSpawn(t.Context(), req, dir, id, "0.6", "agent"); ref != nil {
			t.Fatalf("price %s = %v", id, ref)
		}
	}
	if _, ref := AuthorizeSpawn(t.Context(), req, dir, "loop-x-2-review", ""); ref == nil || ref.Code != "spend-capped" {
		t.Fatalf("third spawn = %v, want spend-capped", ref)
	}
}

func admitAll(t *testing.T, req *core.RunRequest, dir, model string, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if _, ref := AuthorizeSpawn(t.Context(), req, dir, id, model); ref != nil {
			t.Fatalf("admit %s = %v", id, ref)
		}
	}
}

func TestReceiptIDsStayDistinctUnderOneClock(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := spawnBundle(t, root)
	ids := map[string]bool{}
	for range 2 {
		req := request(root, &scripted{})
		req.Now = mayNow
		st := &state{req: req}
		if ref := st.spendReceipt(t.Context(), dir, "exec-1", 1, nil, spend.Projection{}, spend.Policy{}); ref != nil {
			t.Fatal(ref)
		}
		ids[st.receiptID] = true
	}
	if len(ids) != 2 {
		t.Fatalf("receipt ids = %v, want two distinct invocations", ids)
	}
}
