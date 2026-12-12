package verify_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testenv"
	"github.com/stainless-code/verdict/internal/verify"
)

func edgeRun(t *testing.T, dir, home string, env map[string]string, jsonMode bool, args ...string) (int, string) {
	t.Helper()
	t.Chdir(dir)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	full := map[string]string{"HOME": home}
	for k, v := range env {
		full[k] = v
		t.Setenv(k, v)
	}
	var out, derr strings.Builder
	r := &cli.Runner{
		Cmd: "verify", Repo: "acme/app", Pr: "5201",
		Out: &out, Diag: &derr, Human: &out,
		Now: time.Now, Effective: cli.Defaults(),
		JSONMode: jsonMode, EnvNoColor: true,
	}
	if jsonMode {
		r.Human = &derr
	}
	code := verify.Run(context.Background(), r, withoutJSON(args), readcommon.Request{
		Runtime: &core.Runtime{Env: full}, Repo: "acme/app", Pr: "5201", Root: &dir,
	})
	return code, out.String()
}

func withoutJSON(args []string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		if a != "--json" {
			out = append(out, a)
		}
	}
	return out
}

func edgePatch(t *testing.T, dir, cmd string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, ".git")); os.IsNotExist(err) {
		git := exec.CommandContext(t.Context(), "git", "init", "-q", dir)
		git.WaitDelay = 10 * time.Second
		if out, err := git.CombinedOutput(); err != nil {
			t.Fatalf("git init: %v\n%s", err, out)
		}
	}
	bdir := filepath.Join(dir, ".verdict", "state", "5201")
	if err := os.MkdirAll(bdir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc, err := json.Marshal(map[string]string{"verifyCmd": cmd})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bdir, "patch.json"), doc, 0o644); err != nil {
		t.Fatal(err)
	}
}

func edgeRecord(t *testing.T, dir string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, ".verdict", "state", "5201", "patch.json"))
	if err != nil {
		t.Fatalf("read patch.json: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode patch.json: %v", err)
	}
	return doc
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pid file %s: %v", path, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		t.Fatalf("pid file %s = %q: %v", path, raw, err)
	}
	return pid
}

func requireProcessGone(t *testing.T, pid int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		t.Fatalf("find pid %d: %v", pid, err)
	}
	t.Cleanup(func() {
		_ = proc.Kill() //nolint:errcheck // best-effort cleanup of a survivor after the failure
	})
	testenv.Until(t, func() bool {
		return proc.Signal(syscall.Signal(0)) != nil
	})
}

func verifyMarker(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, ".verdict", "state", "5201", ".verify.timeout"))
	if err != nil {
		t.Fatalf("read .verify.timeout: %v", err)
	}
	return string(raw)
}

func TestVerifyContractTimeoutTreeKill(t *testing.T) {
	dir := t.TempDir()
	pid := pidFile(t)
	edgePatch(t, dir, `trap '' TERM; (trap '' TERM; sleep 30 & echo $! > "$EDGE_PID"; wait) & sleep 30`)
	code, _ := edgeRun(t, dir, t.TempDir(), map[string]string{"EDGE_PID": pid}, true, "--json", "--timeout", "2",
		"--env-allowlist", "EDGE_PID")
	rec := edgeRecord(t, dir)
	if rec["timedOut"] != true {
		t.Fatalf("timedOut = %v exit = %d, want true\n%v", rec["timedOut"], code, rec)
	}
	if got := verifyMarker(t, dir); got != "timeout after 2s\n" {
		t.Errorf(".verify.timeout = %q, want the 2s timeout line", got)
	}
	requireProcessGone(t, readPID(t, pid))
}

func pidFile(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "child.pid")
}

func TestVerifyContractOrphanSweep(t *testing.T) {
	dir := t.TempDir()
	pid := pidFile(t)
	edgePatch(t, dir, `(sleep 30 & echo $! > "$EDGE_PID")`)
	code, _ := edgeRun(t, dir, t.TempDir(), map[string]string{"EDGE_PID": pid}, true, "--json", "--timeout", "3",
		"--env-allowlist", "EDGE_PID")
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (decoy exit)", code)
	}
	rec := edgeRecord(t, dir)
	if rec["timedOut"] != true {
		t.Fatalf("timed_out = %v, want true\n%v", rec["timedOut"], rec)
	}
	if got := verifyMarker(t, dir); got != "orphaned command tree killed after exit\n" {
		t.Errorf(".verify.timeout = %q, want the orphan marker", got)
	}
	requireProcessGone(t, readPID(t, pid))
}

func TestVerifyContractTruncatedOutput(t *testing.T) {
	dir := t.TempDir()
	edgePatch(t, dir, `yes | head -c 2097152`)
	code, _ := edgeRun(t, dir, t.TempDir(), nil, true, "--json", "--timeout", "10")
	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	raw, err := os.ReadFile(filepath.Join(dir, ".verdict", "state", "5201", ".verify.out"))
	if err != nil {
		t.Fatalf("read .verify.out: %v", err)
	}
	if len(raw) > coreexec.VerifyOutputCap+256 {
		t.Errorf(".verify.out = %d bytes, want <= the %d-byte cap plus the marker", len(raw), coreexec.VerifyOutputCap)
	}
	if !strings.Contains(string(raw), "output truncated") {
		t.Errorf(".verify.out carries no truncation marker")
	}
	rec := edgeRecord(t, dir)
	tail, ok := rec["verifiedTail"].(string)
	if !ok || !strings.Contains(tail, "truncated") {
		t.Errorf("verifiedTail = %q, want the truncation marker", tail)
	}
}

func TestVerifyContractRedaction(t *testing.T) {
	dir := t.TempDir()
	edgePatch(t, dir, `printf '%s' "$EVAL_PROBE_TOKEN"`)
	env := map[string]string{"EVAL_PROBE_TOKEN": "supersecretvalue123"}
	code, _ := edgeRun(t, dir, t.TempDir(), env, true, "--json", "--timeout", "10", "--env-allowlist", "EVAL_PROBE_TOKEN")
	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	rec := edgeRecord(t, dir)
	tail, ok := rec["verifiedTail"].(string)
	if !ok || tail == "" {
		t.Fatalf("recorded tail empty, want redacted output\n%v", rec)
	}
	if strings.Contains(tail, "supersecretvalue123") {
		t.Fatalf("recorded tail leaks the secret:\n%v", rec)
	}
	if !strings.Contains(tail, "***REDACTED***") {
		t.Fatalf("recorded tail carries no redaction marker:\n%v", rec)
	}
	raw, err := os.ReadFile(filepath.Join(dir, ".verdict", "state", "5201", ".verify.out"))
	if err != nil || !strings.Contains(string(raw), "supersecretvalue123") {
		t.Fatalf(".verify.out = %q, want raw output", raw)
	}
}

func TestVerifyContractDefaultDenyEnv(t *testing.T) {
	dir := t.TempDir()
	edgePatch(t, dir, `printf 'tok=%s custom=%s' "$EVAL_PROBE_TOKEN" "$EVAL_CUSTOM_VAR"`)
	env := map[string]string{
		"EVAL_PROBE_TOKEN": "supersecretvalue123",
		"EVAL_CUSTOM_VAR":  "customvalue456",
	}
	code, stdout := edgeRun(t, dir, t.TempDir(), env, true, "--json", "--timeout", "10")
	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	raw, err := os.ReadFile(filepath.Join(dir, ".verdict", "state", "5201", ".verify.out"))
	if err != nil || string(raw) != "tok= custom=" {
		t.Fatalf(".verify.out = %q, want \"tok= custom=\"", raw)
	}
	if !strings.Contains(stdout, "EVAL_CUSTOM_VAR") || !strings.Contains(stdout, "EVAL_PROBE_TOKEN") {
		t.Fatalf("warnings missing dropped variable names:\n%s", stdout)
	}
	if strings.Contains(stdout, "supersecretvalue123") || strings.Contains(stdout, "customvalue456") {
		t.Fatalf("stdout leaked dropped variable values:\n%s", stdout)
	}
}

func TestVerifyContractShapeRedaction(t *testing.T) {
	dir := t.TempDir()
	edgePatch(t, dir, `printf '\033[31m%s\033[0m\r\n' "Authorization: Bearer ghp_0123456789abcdefghij"`+
		`; printf 'clone https://alice:s3cretpw@example.invalid/r.git\n'`)
	if code, _ := edgeRun(t, dir, t.TempDir(), nil, true, "--json", "--timeout", "10"); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	rec := edgeRecord(t, dir)
	tail, ok := rec["verifiedTail"].(string)
	if !ok || tail == "" {
		t.Fatalf("recorded tail empty, want redacted output\n%v", rec)
	}
	checkTailRedacted(t, tail)
	checkRawOutputKept(t, dir)
}

func checkTailRedacted(t *testing.T, tail string) {
	t.Helper()
	for _, leak := range []string{"ghp_0123456789abcdefghij", "s3cretpw", "\x1b", "\r"} {
		if strings.Contains(tail, leak) {
			t.Fatalf("recorded tail leaks %q:\n%q", leak, tail)
		}
	}
	for _, want := range []string{
		"Authorization: ***REDACTED***",
		"clone https://***REDACTED***@example.invalid/r.git",
	} {
		if !strings.Contains(tail, want) {
			t.Fatalf("recorded tail misses %q:\n%q", want, tail)
		}
	}
}

func checkRawOutputKept(t *testing.T, dir string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, ".verdict", "state", "5201", ".verify.out"))
	if err != nil {
		t.Fatalf("read .verify.out: %v", err)
	}
	if !strings.Contains(string(raw), "ghp_0123456789abcdefghij") || !strings.Contains(string(raw), "\x1b") {
		t.Fatalf(".verify.out = %q, want raw output", raw)
	}
}

func TestVerifyContractNoColor(t *testing.T) {
	dir := t.TempDir()
	edgePatch(t, dir, `printf '%s' "$NO_COLOR"`)
	code, _ := edgeRun(t, dir, t.TempDir(), nil, true, "--json", "--timeout", "10")
	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	raw, err := os.ReadFile(filepath.Join(dir, ".verdict", "state", "5201", ".verify.out"))
	if err != nil || string(raw) != "1" {
		t.Fatalf(".verify.out = %q, want NO_COLOR=1", raw)
	}
}

func TestVerifyContractStdinClosed(t *testing.T) {
	dir := t.TempDir()
	edgePatch(t, dir, `read -r line || true`)
	code, _ := edgeRun(t, dir, t.TempDir(), nil, true, "--json", "--timeout", "10")
	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	rec := edgeRecord(t, dir)
	if timed, ok := rec["timedOut"].(bool); !ok || timed {
		t.Fatalf("timedOut = %v, want false\n%v", rec["timedOut"], rec)
	}
}

func TestVerifyContractBundleGates(t *testing.T) {
	dir := t.TempDir()
	assertGateRefusal(t, dir, "missing-patch")
	writeBarePatch(t, dir)
	assertGateRefusal(t, dir, "no-verify-cmd")
	edgePatch(t, dir, "")
	assertGateRefusal(t, dir, "no-verify-cmd")
	edgePatch(t, dir, `printf ok`)
	assertBadTimeouts(t, dir)
	code, _ := edgeRun(t, dir, t.TempDir(), nil, false, "--bogus")
	if code != 2 {
		t.Fatalf("unknown flag exit = %d, want 2", code)
	}
}

func assertGateRefusal(t *testing.T, dir, want string) {
	t.Helper()
	code, stdout := edgeRun(t, dir, t.TempDir(), nil, true, "--json", "--timeout", "10")
	if code != 1 || edgeCode(stdout) != want {
		t.Fatalf("exit = %d code = %q, want 1/%s\n%s", code, edgeCode(stdout), want, stdout)
	}
}

func writeBarePatch(t *testing.T, dir string) {
	t.Helper()
	bdir := filepath.Join(dir, ".verdict", "state", "5201")
	if err := os.MkdirAll(bdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bdir, "patch.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertBadTimeouts(t *testing.T, dir string) {
	t.Helper()
	for _, timeout := range []string{"0", "abc", "-5", "99999999999999999999"} {
		code, stdout := edgeRun(t, dir, t.TempDir(), nil, true, "--json", "--timeout", timeout)
		if code != 1 || edgeCode(stdout) != "bad-timeout" {
			t.Fatalf("timeout %q exit = %d code = %q, want 1/bad-timeout\n%s", timeout, code, edgeCode(stdout), stdout)
		}
	}
}

func edgeCode(stdout string) string {
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		return "undecodable: " + stdout
	}
	e, ok := doc["error"].(map[string]any)
	if !ok {
		return ""
	}
	c, ok := e["code"].(string)
	if !ok {
		return ""
	}
	return c
}

func TestVerifyContractCancelIsNotATimeout(t *testing.T) {
	dir := t.TempDir()
	pid := pidFile(t)
	edgePatch(t, dir, `sleep 120 & echo $! > "$EDGE_PID"; wait`)
	code, stdout := runVerifyCanceledOnceUp(t, dir, pid)
	if code != cli.ExitBroke {
		t.Fatalf("exit = %d, want %d (canceled)\nstdout: %s", code, cli.ExitBroke, stdout)
	}
	if !strings.Contains(stdout, `"code": "canceled"`) {
		t.Errorf("stdout lacks the canceled refusal:\n%s", stdout)
	}
	bundle := filepath.Join(dir, ".verdict", "state", "5201")
	if marker, _ := os.ReadFile(filepath.Join(bundle, ".verify.timeout")); len(marker) > 0 { //nolint:errcheck // an absent marker is the passing case
		t.Errorf(".verify.timeout = %q, want no timeout recorded for a cancel", marker)
	}
	patch := mustRead(t, filepath.Join(bundle, "patch.json"))
	if strings.Contains(patch, "timedOut") || strings.Contains(patch, `"exit"`) {
		t.Errorf("patch.json recorded a verify outcome for a canceled run: %s", patch)
	}
	requireProcessGone(t, readPID(t, pid))
}

func runVerifyCanceledOnceUp(t *testing.T, dir, pid string) (int, string) {
	t.Helper()
	home := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", home)
	var out, derr strings.Builder
	r := &cli.Runner{
		Cmd: "verify", Repo: "acme/app", Pr: "5201",
		Out: &out, Diag: &derr, Human: &derr,
		Now: time.Now, Effective: cli.Defaults(),
		JSONMode: true, EnvNoColor: true,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	returned := make(chan struct{})
	var watch sync.WaitGroup
	watch.Go(func() {
		for !pidReported(pid) {
			select {
			case <-returned:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
		cancel()
	})
	t.Setenv("EDGE_PID", pid)
	code := verify.Run(ctx, r, []string{"--env-allowlist", "EDGE_PID"}, readcommon.Request{
		Runtime: &core.Runtime{Env: map[string]string{"HOME": home, "EDGE_PID": pid}}, Repo: "acme/app", Pr: "5201", Root: &dir,
	})
	close(returned)
	watch.Wait()
	return code, out.String()
}

func pidReported(path string) bool {
	raw, err := os.ReadFile(path)
	return err == nil && strings.HasSuffix(string(raw), "\n")
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
