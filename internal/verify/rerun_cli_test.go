//go:build !windows

package verify_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/testenv"
)

const bundleRel = ".verdict/state/5201/"

type verifyEnvelope struct {
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Data     core.VerifyData `json:"data"`
	Warnings []string        `json:"warnings"`
}

func jsonVerify(t *testing.T, root string, env map[string]string, args ...string) *verifyEnvelope {
	t.Helper()
	_, out := edgeRun(t, root, t.TempDir(), env, true, args...)
	var got verifyEnvelope
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("envelope: %v\n%s", err, out)
	}
	return &got
}

func requireRefusal(t *testing.T, got *verifyEnvelope, code, want string) {
	t.Helper()
	if got.Error == nil || got.Error.Code != code || !strings.Contains(got.Error.Message, want) {
		t.Errorf("envelope error = %+v, want %s %q", got.Error, code, want)
	}
}

func rewriteHistory(t *testing.T, root string, edit func(*core.VerifyRun)) {
	t.Helper()
	history := readHistory(t, root)
	for i := range history.Runs {
		edit(&history.Runs[i])
	}
	raw, err := json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	writeTreeFile(t, root, bundleRel+"verify-history.json", string(raw))
}

func sandboxMissing(t *testing.T, got *verifyEnvelope) {
	t.Helper()
	if got.Error != nil && got.Error.Code == "sandbox-unavailable" {
		testenv.SkipMechanismf(t, "no enforced sandbox on this host: %s", got.Error.Message)
	}
}

func readHistory(t *testing.T, root string) core.VerifyHistory {
	t.Helper()
	var h core.VerifyHistory
	if err := json.Unmarshal([]byte(mustRead(t, filepath.Join(root, bundleRel+"verify-history.json"))), &h); err != nil {
		t.Fatal(err)
	}
	return h
}

func statuses(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	runs := readHistory(t, root).Runs
	for i := range runs {
		if r := &runs[i]; r.Rerun {
			out = append(out, "rerun:"+r.Status)
		} else {
			out = append(out, r.Status)
		}
	}
	return out
}

func requireStatus(t *testing.T, got *verifyEnvelope, status string, exit int) {
	t.Helper()
	if got.Error != nil {
		t.Fatalf("refused: %s %s", got.Error.Code, got.Error.Message)
	}
	if got.Data.Status != status || got.Data.Exit != exit {
		t.Fatalf("status %q exit %d, want %q exit %d (warnings %q)",
			got.Data.Status, got.Data.Exit, status, exit, got.Warnings)
	}
}

func TestRerunFreshPassThenStaleAfterEdit(t *testing.T) {
	root := committedRepo(t)
	requireStatus(t, jsonVerify(t, root, nil), "fresh-pass", 0)
	requireStatus(t, jsonVerify(t, root, nil, "--rerun"), "fresh-pass", 0)
	receipt := mustRead(t, filepath.Join(root, bundleRel+"verify-receipt.json"))

	writeTreeFile(t, root, "marker.txt", "edited\n")
	for range 2 {
		got := jsonVerify(t, root, nil, "--rerun")
		requireStatus(t, got, "stale", -1)
		if len(got.Data.Checks) != 1 || got.Data.Checks[0].Exit != nil ||
			!strings.Contains(got.Data.Checks[0].Stale, "the recorded run tested") {
			t.Fatalf("checks = %+v, want one stale row with no exit and a reason", got.Data.Checks)
		}
	}
	if after := mustRead(t, filepath.Join(root, bundleRel+"verify-receipt.json")); after != receipt {
		t.Errorf("a stale re-run rewrote the receipt:\n%s", after)
	}
	requireStatus(t, jsonVerify(t, root, nil), "fresh-pass", 0)
	requireStatus(t, jsonVerify(t, root, nil, "--rerun"), "fresh-pass", 0)

	want := []string{"fresh-pass", "rerun:fresh-pass", "rerun:stale", "rerun:stale", "fresh-pass", "rerun:fresh-pass"}
	if got := statuses(t, root); !slices.Equal(got, want) {
		t.Errorf("history = %q, want %q", got, want)
	}
}

func TestRerunStaleWhenTheBundleGradesOtherContent(t *testing.T) {
	root := committedRepo(t)
	requireStatus(t, jsonVerify(t, root, nil), "fresh-pass", 0)
	writeTreeFile(t, root, bundleRel+"PR.json", `{"headRefOid":"`+gitOrFatal(t, root, "commit-tree", "-m", "other",
		gitOrFatal(t, root, "mktree"))+`"}`)
	got := jsonVerify(t, root, nil, "--rerun")
	requireStatus(t, got, "stale", -1)
	if !strings.Contains(got.Data.Checks[0].Stale, "the bundle grades tree") {
		t.Errorf("stale = %q", got.Data.Checks[0].Stale)
	}
}

func TestRerunFail(t *testing.T) {
	root := committedRepo(t)
	writeTreeFile(t, root, bundleRel+"patch.json", `{"verifyCmd":"test \"$PROOF\" = on"}`)
	requireStatus(t, jsonVerify(t, root, map[string]string{"PROOF": "on"}, "--env-allowlist", "PROOF"), "fresh-pass", 0)
	writeTreeFile(t, root, bundleRel+"patch.json", `{"verifyCmd":"true"}`)

	got := jsonVerify(t, root, map[string]string{"PROOF": "off"}, "--rerun", "--env-allowlist", "PROOF")
	requireStatus(t, got, "fail", 1)
	if len(got.Data.Checks) != 1 || got.Data.Checks[0].Command != `test "$PROOF" = on` ||
		len(got.Data.Checks[0].PostureDiffers) != 0 {
		t.Fatalf("checks = %+v", got.Data.Checks)
	}
	var receipt core.VerifyReceipt
	if err := json.Unmarshal([]byte(mustRead(t, filepath.Join(root, bundleRel+"verify-receipt.json"))), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.Exit != 1 || !slices.Equal(receipt.EnvAllowlist, []string{"PROOF"}) {
		t.Errorf("receipt = %+v, want the failure and its env allowance", receipt)
	}
	if patch := mustRead(t, filepath.Join(root, bundleRel+"patch.json")); patch != `{"verifyCmd":"true"}` {
		t.Errorf("patch.json took another command's outcome: %s", patch)
	}
}

func TestRerunPostureNarrowerSaysItDiffers(t *testing.T) {
	root := committedRepo(t)
	writeTreeFile(t, root, bundleRel+"patch.json", `{"verifyCmd":"test \"$PROOF\" = on"}`)
	env := map[string]string{"PROOF": "on"}
	requireStatus(t, jsonVerify(t, root, env, "--env-allowlist", "PROOF"), "fresh-pass", 0)
	got := jsonVerify(t, root, env, "--rerun")
	requireStatus(t, got, "fail", 1)
	want := []string{"env PROOF was passed then and is not now (to record a run that passes it, " +
		"run verdict verify --env-allowlist PROOF without --rerun)"}
	if !slices.Equal(got.Data.Checks[0].PostureDiffers, want) {
		t.Errorf("postureDiffers = %q, want %q", got.Data.Checks[0].PostureDiffers, want)
	}
	requireRefusal(t, jsonVerify(t, root, env, "--rerun", "--env-allowlist", "PROOF"), "posture-broader", "PROOF")
	requireStatus(t, jsonVerify(t, root, env, "--env-allowlist", "PROOF"), "fresh-pass", 0)
	requireStatus(t, jsonVerify(t, root, env, "--rerun", "--env-allowlist", "PROOF"), "fresh-pass", 0)
}

func TestRerunRefusesABroaderPosture(t *testing.T) {
	for _, tc := range []struct {
		name, mechanism, want string
		args                  []string
	}{
		{name: "unwrapped-after-bwrap", mechanism: "bwrap", want: "so nothing ran; pass --sandbox"},
		{name: "unwrapped-after-seatbelt", mechanism: "sandbox-exec", want: "so nothing ran; pass --sandbox"},
		{
			name: "network-only-after-full", mechanism: "bwrap", args: []string{"--sandbox-network-only"},
			want: "so nothing ran; pass --sandbox",
		},
		{
			name: "unwrapped-after-network-only", mechanism: "unshare-net",
			want: "so nothing ran; pass --sandbox or --sandbox-network-only",
		},
		{name: "new-env-name", args: []string{"--env-allowlist", "AWS_SECRET_ACCESS_KEY"}, want: "no recorded run passed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := committedRepo(t)
			requireStatus(t, jsonVerify(t, root, nil), "fresh-pass", 0)
			rewriteHistory(t, root, func(r *core.VerifyRun) { r.SandboxMechanism = tc.mechanism })
			got := jsonVerify(t, root, nil, append([]string{"--rerun"}, tc.args...)...)
			requireRefusal(t, got, "posture-broader", tc.want)
			if after := readHistory(t, root); len(after.Runs) != 1 {
				t.Errorf("a refused re-run recorded %d runs", len(after.Runs))
			}
		})
	}
}

func TestRerunHoldsARecordedCommandToTheGate(t *testing.T) {
	root := committedRepo(t)
	writeTreeFile(t, root, bundleRel+"verify-history.json", `{"schema_version":"1","dropped":0,"runs":[`+
		`{"at":"2026-12-01T00:00:00Z","command":"curl -o page.html https://127.0.0.1:1","tree":"abc","status":"fresh-pass","exit":0}]}`)
	got := jsonVerify(t, root, nil, "--rerun")
	if got.Error == nil || got.Error.Code != "verify-networked" {
		t.Fatalf("envelope = %+v, want verify-networked", got.Error)
	}
}

func TestRerunRefusals(t *testing.T) {
	root := committedRepo(t)
	requireRefusal(t, jsonVerify(t, root, nil, "--rerun"), "no-verify-history", "records no verify run to replay")
	for _, flags := range [][]string{{"--group", "group-a1"}, {"--command", "true"}} {
		got := jsonVerify(t, root, nil, append([]string{"--rerun"}, flags...)...)
		requireRefusal(t, got, "bad-flags", "drop --group and --command")
	}
	writeTreeFile(t, root, bundleRel+"verify-history.json", `{"schema_version":"1","dropped":0,"runs":[],"x":1}`)
	for _, args := range [][]string{nil, {"--rerun"}} {
		requireRefusal(t, jsonVerify(t, root, nil, args...), "corrupt-store", "move the file aside")
	}
	if _, err := os.Stat(filepath.Join(root, bundleRel+"verify-receipt.json")); !os.IsNotExist(err) {
		t.Errorf("a run over a damaged history left a receipt: %v", err)
	}
}

func TestRerunGroup(t *testing.T) {
	root, _, dir := setupCLIGroupRepo(t)
	requireStatus(t, jsonVerify(t, root, nil, "--group", "group-a1", "--command", "grep -q root marker.txt"), "fresh-pass", 0)
	got := jsonVerify(t, root, nil, "--rerun")
	requireStatus(t, got, "fresh-pass", 0)
	if len(got.Data.Checks) != 1 || got.Data.Checks[0].Group != "group-a1" {
		t.Fatalf("checks = %+v", got.Data.Checks)
	}
	writeTreeFile(t, root, "marker.txt", "root edited\n")
	requireStatus(t, jsonVerify(t, root, nil, "--rerun"), "stale", -1)

	rewriteHistory(t, root, func(r *core.VerifyRun) { r.Group = "group-gone" })
	got = jsonVerify(t, root, nil, "--rerun")
	requireStatus(t, got, "stale", -1)
	if !strings.Contains(got.Data.Checks[0].Stale, "no group group-gone any more") {
		t.Errorf("stale = %q (bundle %s)", got.Data.Checks[0].Stale, dir)
	}
}

func TestVerifySaysWhatTheHistoryDrops(t *testing.T) {
	root := committedRepo(t)
	row := `{"at":"2026-12-01T00:00:00Z","command":"true","tree":"abc","status":"fresh-pass","exit":0}`
	writeTreeFile(t, root, bundleRel+"verify-history.json",
		`{"schema_version":"1","dropped":4,"runs":[`+strings.Repeat(row+",", 19)+row+`]}`)
	got := jsonVerify(t, root, nil)
	want := "verify-history.json dropped 1 older run, 5 in all: it keeps the newest 20 per check, under 1 MiB"
	if !slices.Contains(got.Warnings, want) {
		t.Errorf("warnings = %q, want %q", got.Warnings, want)
	}
	if h := readHistory(t, root); len(h.Runs) != 20 || h.Dropped != 5 {
		t.Errorf("history holds %d runs, dropped %d", len(h.Runs), h.Dropped)
	}
}

func TestRerunRecordsAndMatchesTheRealSandbox(t *testing.T) {
	root := committedRepo(t)
	first := jsonVerify(t, root, nil, "--sandbox")
	sandboxMissing(t, first)
	requireStatus(t, first, "fresh-pass", 0)
	mechanism := first.Data.SandboxMechanism
	requireRecordedMechanism(t, root, mechanism)
	requireRefusal(t, jsonVerify(t, root, nil, "--rerun"), "posture-broader", "pass --sandbox")
	got := jsonVerify(t, root, nil, "--rerun", "--sandbox")
	requireStatus(t, got, "fresh-pass", 0)
	if got.Data.Checks[0].SandboxMechanism != mechanism || len(got.Data.Checks[0].PostureDiffers) != 0 {
		t.Errorf("check = %+v, want %s with no difference", got.Data.Checks[0], mechanism)
	}
}

func requireRecordedMechanism(t *testing.T, root, mechanism string) {
	t.Helper()
	var receipt core.VerifyReceipt
	if err := json.Unmarshal([]byte(mustRead(t, filepath.Join(root, bundleRel+"verify-receipt.json"))), &receipt); err != nil {
		t.Fatal(err)
	}
	run := readHistory(t, root).Runs[0]
	got := []string{receipt.SandboxMechanism, run.SandboxMechanism}
	if mechanism == "" || !slices.Equal(got, []string{mechanism, mechanism}) || !receipt.Sandboxed || !run.Sandboxed {
		t.Fatalf("mechanism %q: receipt %+v, history %+v", mechanism, receipt, run)
	}
}

func TestRerunNarrowerSandboxSaysItDiffers(t *testing.T) {
	root := committedRepo(t)
	requireStatus(t, jsonVerify(t, root, nil), "fresh-pass", 0)
	got := jsonVerify(t, root, nil, "--rerun", "--sandbox")
	sandboxMissing(t, got)
	requireStatus(t, got, "fresh-pass", 0)
	differs := got.Data.Checks[0].PostureDiffers
	if len(differs) != 1 || !strings.HasPrefix(differs[0], "sandbox was none then and is ") {
		t.Errorf("postureDiffers = %q", differs)
	}
}

type spawnCounter struct{ shells int }

func (c *spawnCounter) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if len(cmd.Argv) > 0 && cmd.Argv[0] == "bash" {
		c.shells++
	}
	return coreexec.Watchdog{}.Run(ctx, cmd)
}

func TestADamagedHistoryRunsNothing(t *testing.T) {
	root, head, _ := setupCLIGroupRepo(t)
	writeTreeFile(t, root, bundleRel+"PR.json", `{"headRefOid":"`+head+`","baseRefOid":"`+head+`","state":"OPEN"}`)
	writeTreeFile(t, root, bundleRel+"patch.json", `{"verifyCmd":"true"}`)
	writeTreeFile(t, root, bundleRel+"verify-history.json", `not json`)
	for name, req := range map[string]verifycore.Request{
		"patch": {},
		"group": {Group: "group-a1", Command: "true"},
	} {
		counter := &spawnCounter{}
		req.ReadRequest = core.ReadRequest{
			Runtime: &core.Runtime{Commander: counter}, Repo: "acme/app", Pr: "5201", RepoRoot: root,
		}
		req.TimeoutRaw, req.Environ = "30", os.Environ()
		_, ref := verifycore.Run(t.Context(), &req)
		if ref == nil || ref.Code != "corrupt-store" || counter.shells != 0 {
			t.Errorf("%s: refusal %v after %d shells, want corrupt-store after none", name, ref, counter.shells)
		}
	}
}

type historyBreaker struct{ path string }

func (b historyBreaker) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if len(cmd.Argv) > 0 && cmd.Argv[0] == "bash" {
		if err := os.WriteFile(b.path, []byte("not json"), 0o600); err != nil {
			return core.Result{}, err
		}
	}
	return coreexec.Watchdog{}.Run(ctx, cmd)
}

func TestAGroupRunThatCannotRecordLeavesNoEarlierPass(t *testing.T) {
	root, _, dir := setupCLIGroupRepo(t)
	requireStatus(t, jsonVerify(t, root, nil, "--group", "group-a1", "--command", "true"), "fresh-pass", 0)
	receipt := filepath.Join(dir, "validation-group-a1.json")
	mustRead(t, receipt)
	req := verifycore.Request{
		Runtime: &core.Runtime{Commander: historyBreaker{path: filepath.Join(dir, "verify-history.json")}},
		Repo:    "acme/app", Pr: "5201", RepoRoot: root,
		Group: "group-a1", Command: "false", TimeoutRaw: "30", Environ: os.Environ(),
	}
	if _, ref := verifycore.Run(t.Context(), &req); ref == nil || ref.Code != "corrupt-store" {
		t.Fatalf("refusal %v, want corrupt-store", ref)
	}
	if _, err := os.Stat(receipt); !os.IsNotExist(err) {
		t.Errorf("the earlier passing receipt is still there: %v", err)
	}
}
