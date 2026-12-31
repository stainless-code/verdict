//go:build unix

package backtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/testenv"
	"github.com/stainless-code/verdict/internal/testkit"
)

const (
	agentFailedCode  = "agent-failed"
	agentMissingCode = "agent-missing"
	badRangeCode     = "bad-range"
	agentTimeoutCode = "agent-timeout"
	checkoutFailCode = "backtest-failed"
	runMismatchCode  = "run-mismatch"
	canceledCode     = "canceled"
	statusOKCode     = "ok"
	stopCompleteCode = "complete"
	modeReplayCode   = "replay"
)

var replayRowPRs = []int{2, 1}

func (f *replayFixture) rewriteMine(t *testing.T, mutate func(*MineDoc)) {
	t.Helper()
	doc := f.mine
	doc.Candidates = slices.Clone(f.mine.Candidates)
	mutate(&doc)
	f.mine = doc
	f.writeMine(t, replayTestRun, &doc)
}

func editCandidate(t *testing.T, doc *MineDoc, pr int, mutate func(*Candidate)) {
	t.Helper()
	for i := range doc.Candidates {
		if doc.Candidates[i].PR != nil && *doc.Candidates[i].PR == pr {
			mutate(&doc.Candidates[i])
			return
		}
	}
	t.Fatalf("the fixture mined no PR #%d", pr)
}

func repeatCandidates(doc *MineDoc, n int) {
	for len(doc.Candidates) < n {
		doc.Candidates = append(doc.Candidates, doc.Candidates[0])
	}
}

func runReplayOK(t *testing.T, req *ReplayRequest) *ReplayResponse {
	t.Helper()
	resp, ref := RunReplay(t.Context(), req)
	if ref != nil {
		t.Fatalf("refusal %s: %s", ref.Code, ref.Message)
	}
	return resp
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func (f *replayFixture) bundlePath(n int) string {
	return filepath.Join(f.repo.dir, ".verdict", "state", "local-bt-"+strconv.Itoa(n)+"-"+replayTestRun)
}

func (f *replayFixture) prPath(n int) string {
	return filepath.Join(f.repo.dir, ".verdict", "backtest", replayTestRun, "prs",
		fmt.Sprintf("%03d", n), "replay.json")
}

var pinnedExe = sync.OnceValues(func() (*os.File, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return os.Open(exe)
})

func plantFakeBinary(t *testing.T, dst string) {
	t.Helper()
	src, err := pinnedExe()
	if err != nil {
		t.Fatalf("open the test binary: %v", err)
	}
	materializeFakeBinary(t, dst, src)
}

func materializeFakeBinary(t *testing.T, dst string, src *os.File) {
	t.Helper()
	info, err := src.Stat()
	if err != nil {
		t.Fatalf("stat the pinned test binary: %v", err)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatalf("create the fake agent: %v", err)
	}
	if _, err := io.Copy(out, io.NewSectionReader(src, 0, info.Size())); err != nil {
		_ = out.Close()
		t.Fatalf("materialize the fake agent: %v", err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close the fake agent: %v", err)
	}
	settleForks()
}

func settleForks() {
	syscall.ForkLock.Lock()
	defer syscall.ForkLock.Unlock()
}

func (f *replayFixture) plant(t *testing.T, mode, price string) {
	t.Helper()
	f.pathWithoutAgents(t)
	plantFakeBinary(t, filepath.Join(f.agentPath(), "claude"))
	f.setEnv(fakeAgentEnv, mode)
	f.setEnv(fakeAgentCostEnv, price)
	f.setEnv(fakeAgentLogEnv, f.log)
	f.setEnv("GORACE", fakeAgentRace(os.Getenv("GORACE")))
}

func fakeAgentRace(operator string) string {
	if strings.Contains(operator, "atexit_sleep_ms=") {
		return operator
	}
	if operator == "" {
		return "atexit_sleep_ms=0"
	}
	return operator + " atexit_sleep_ms=0"
}

func (f *replayFixture) pathWithoutAgents(t *testing.T) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("git is not installed: %v", err)
	}
	if resolved, err := filepath.EvalSymlinks(git); err == nil {
		git = resolved
	}
	dir := t.TempDir()
	if err := os.Symlink(git, filepath.Join(dir, "git")); err != nil {
		t.Fatalf("link git: %v", err)
	}
	f.setEnv("PATH", dir)
	f.look = func(name string) (string, error) { return lookPathIn(dir, name) }
}

func lookPathIn(dir, name string) (string, error) {
	path := filepath.Join(dir, name)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Mode().Perm()&0o111 == 0 {
		return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
	}
	return path, nil
}

func (f *replayFixture) launches(t *testing.T) int {
	t.Helper()
	raw, err := os.ReadFile(f.log)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return len(strings.FieldsFunc(string(raw), func(r rune) bool { return r == '\n' }))
}

func (f *replayFixture) launchLines(t *testing.T) [][]string {
	t.Helper()
	raw, err := os.ReadFile(f.log)
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	out := make([][]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, strings.Split(row, "\t"))
	}
	return out
}

func (f *replayFixture) candidateHead(t *testing.T, pr int) string {
	t.Helper()
	for i := range f.mine.Candidates {
		if f.mine.Candidates[i].PR != nil && *f.mine.Candidates[i].PR == pr {
			return f.mine.Candidates[i].Head
		}
	}
	t.Fatalf("the fixture mined no PR #%d", pr)
	return ""
}

func storedPR(t *testing.T, f *replayFixture, n int) ReplayPRDoc {
	t.Helper()
	var doc ReplayPRDoc
	if err := json.Unmarshal([]byte(readTestFile(t, f.prPath(n))), &doc); err != nil {
		t.Fatalf("stored row %d: %v", n, err)
	}
	return doc
}

func TestReplayRunsEachCandidateAtItsHistoricalHead(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	resp := runReplayOK(t, f.request(t, nil))
	if len(resp.Warnings) != 0 {
		t.Errorf("warnings = %q; a clean replay warns about nothing", resp.Warnings)
	}
	checkReplayData(t, resp.Data)
	checkHistoricalBundles(t, f)
	checkReplayCheckouts(t, f)
}

func checkReplayData(t *testing.T, data *ReplayData) {
	t.Helper()
	if data.Mode != modeReplayCode || data.Run != replayTestRun || data.Agent != "claude" {
		t.Fatalf("data = mode %q run %q agent %q", data.Mode, data.Run, data.Agent)
	}
	if data.StopReason != stopCompleteCode {
		t.Fatalf("stop reason = %q, want %q", data.StopReason, stopCompleteCode)
	}
	if len(data.PRs) != len(replayRowPRs) {
		t.Fatalf("rows = %d, want the two mined candidates", len(data.PRs))
	}
	for i, wantPR := range replayRowPRs {
		checkReplayRow(t, data.PRs[i], i+1, wantPR)
	}
	if data.Budgets.SpentUSD == nil || *data.Budgets.SpentUSD != 1.2 || data.Budgets.Unpriced != 0 {
		t.Errorf("budgets = %+v; want 1.2 spent over two priced reviews", data.Budgets)
	}
}

func checkReplayRow(t *testing.T, row ReplayPR, n, wantPR int) {
	t.Helper()
	if row.N != n || row.PR == nil || *row.PR != wantPR || row.Status != statusOKCode {
		t.Errorf("row %d = %+v; want n=%d pr=%d status=ok", n, row, n, wantPR)
	}
	if want := "local-bt-" + strconv.Itoa(n) + "-" + replayTestRun; row.Bundle != want {
		t.Errorf("row %d bundle = %q, want %q", n, row.Bundle, want)
	}
	if row.CostUSD == nil || *row.CostUSD != 0.6 {
		t.Errorf("row %d cost = %v, want the reported 0.6", n, row.CostUSD)
	}
}

func checkHistoricalBundles(t *testing.T, f *replayFixture) {
	t.Helper()
	checkBundleDiff(t, f.bundlePath(1), "b/b.txt", "a/a.txt")
	checkBundleDiff(t, f.bundlePath(2), "a/a.txt", "+fixed")
	checkMarker(t, f)
	checkFindings(t, f.bundlePath(1), "b.txt")
	checkFindings(t, f.bundlePath(2), "a.txt")
}

func checkBundleDiff(t *testing.T, dir, want, unwanted string) {
	t.Helper()
	diff := readTestFile(t, filepath.Join(dir, "full.diff"))
	if !strings.Contains(diff, want) || strings.Contains(diff, unwanted) {
		t.Errorf("%s diff does not hold %q alone:\n%s", dir, want, diff)
	}
}

func checkMarker(t *testing.T, f *replayFixture) {
	t.Helper()
	var marker MarkerDoc
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(f.bundlePath(1), "backtest.json"))), &marker); err != nil {
		t.Fatalf("marker: %v", err)
	}
	if marker.Mode != modeReplayCode || marker.Run != replayTestRun || marker.N != 1 || marker.PR == nil || *marker.PR != 2 {
		t.Errorf("marker = %+v", marker)
	}
}

func checkFindings(t *testing.T, dir, path string) {
	t.Helper()
	findings := readTestFile(t, filepath.Join(dir, "findings.json"))
	if !strings.Contains(findings, `"path": "`+path+`"`) {
		t.Errorf("%s findings do not anchor %s:\n%s", dir, path, findings)
	}
}

func checkReplayCheckouts(t *testing.T, f *replayFixture) {
	t.Helper()
	checkNoLeftoverCheckouts(t, f)
	lines := f.launchLines(t)
	if len(lines) != len(replayRowPRs) {
		t.Fatalf("launches = %d, want one per candidate", len(lines))
	}
	for i, line := range lines {
		checkLaunch(t, f, i, line)
	}
}

func checkNoLeftoverCheckouts(t *testing.T, f *replayFixture) {
	t.Helper()
	out := f.repo.git("worktree", "list", "--porcelain")
	if got := strings.Count(out, "worktree "); got != 1 {
		t.Errorf("git still knows %d worktrees; want only the fixture:\n%s", got, out)
	}
	entries, err := os.ReadDir(filepath.Join(f.repo.dir, ".verdict", "state"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".worktree-bt-") {
			t.Errorf("leftover checkout %s", entry.Name())
		}
	}
}

func checkLaunch(t *testing.T, f *replayFixture, i int, line []string) {
	t.Helper()
	wantPR := replayRowPRs[i]
	if want := ".worktree-bt-" + replayTestRun + "-" + strconv.Itoa(i+1); filepath.Base(line[0]) != want {
		t.Errorf("launch %d cwd = %q, want the detached checkout %q", i, line[0], want)
	}
	wantArtifact := ".verdict/state/local-bt-" + strconv.Itoa(i+1) + "-" + replayTestRun + "/review.json"
	if line[1] != wantArtifact {
		t.Errorf("launch %d artifact = %q, want %q", i, line[1], wantArtifact)
	}
	head := f.candidateHead(t, wantPR)
	want := contentPrint(func(name string) ([]byte, bool) {
		if !f.repo.gitAllow("cat-file", "-e", head+":"+name) {
			return nil, false
		}
		return []byte(f.repo.git("show", head+":"+name)), true
	})
	if line[3] != want {
		t.Errorf("launch %d read content %s; PR #%d must be read at its historical head %s", i, line[3], wantPR, head)
	}
}

func TestReplayLongRunIDsKeepDistinctBundles(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	stem := strings.Repeat("a", 41)
	seen := map[string]string{}
	for _, id := range []string{stem + "x", stem + "y"} {
		f.writeMine(t, id, &f.mine)
		data := runReplayOK(t, f.request(t, func(r *ReplayRequest) { r.Run = id })).Data
		want := "local-bt-1-" + id
		if got := data.PRs[0].Bundle; got != want || data.PRs[0].Status != statusOKCode {
			t.Errorf("run %q row 1 = (%q, %q), want (%q, %q)", id, got, data.PRs[0].Status, want, statusOKCode)
		}
		if other, ok := seen[data.PRs[0].Bundle]; ok {
			t.Errorf("runs %q and %q share bundle %q", other, id, data.PRs[0].Bundle)
		}
		seen[data.PRs[0].Bundle] = id
	}
}

func TestReplayRefusesTheRunIDsThatWouldShareABundle(t *testing.T) {
	t.Parallel()
	prefix := strings.Repeat("a", 43)
	for _, id := range []string{prefix + "x", prefix + "y"} {
		f := newReplayFixture(t)
		f.writeMine(t, id, &f.mine)
		ref := runReplayRefusal(t, f.request(t, func(r *ReplayRequest) { r.Run = id }))
		if ref.Code != "bad-slug" || !strings.Contains(ref.Message, "at most 42 bytes") {
			t.Errorf("run %q refused %s: %s; want bad-slug naming the 42-byte cap", id, ref.Code, ref.Message)
		}
		checkNothingBuilt(t, f)
	}
}

func TestReplayResumeSkipsRecordedPRs(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	first := runReplayOK(t, f.request(t, nil)).Data
	if got := f.launches(t); got != 2 {
		t.Fatalf("first run launches = %d, want 2", got)
	}
	second := runReplayOK(t, f.request(t, nil)).Data
	if got := f.launches(t); got != 2 {
		t.Errorf("rerun launches = %d; a recorded PR must not replay", got)
	}
	if jq.Pretty(first.PRs) != jq.Pretty(second.PRs) {
		t.Errorf("rerun rows = %s, want the recorded %s", jq.Pretty(second.PRs), jq.Pretty(first.PRs))
	}
	if second.Budgets.SpentUSD == nil || math.Abs(*second.Budgets.SpentUSD-1.2) > 1e-9 {
		t.Errorf("rerun spend = %v, want the recorded 1.2", second.Budgets.SpentUSD)
	}
}

func TestReplayResumeRefusesAnotherAgentOrPassThrough(t *testing.T) {
	t.Parallel()
	tests := []struct {
		mutate func(*ReplayRequest)
		name   string
	}{
		{mutate: func(r *ReplayRequest) { r.Agent = "codex" }, name: "agent"},
		{mutate: func(r *ReplayRequest) { r.PassThrough = []string{"--model", "other"} }, name: "pass-through"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { checkResumeMismatch(t, tc.mutate) })
	}
}

func checkResumeMismatch(t *testing.T, mutate func(*ReplayRequest)) {
	t.Helper()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	runReplayOK(t, f.request(t, nil))
	ref := runReplayRefusal(t, f.request(t, mutate))
	if ref.Code != runMismatchCode {
		t.Fatalf("code = %q, want %q", ref.Code, runMismatchCode)
	}
	if !strings.Contains(ref.Message, "with agent 'claude'") {
		t.Errorf("refusal does not name the recorded agent: %q", ref.Message)
	}
}

func TestReplayResumeRefusesAReminedCandidate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		mutate func(*Candidate)
		name   string
	}{
		{name: "head", mutate: func(c *Candidate) { c.Head = c.Base }},
		{name: "base", mutate: func(c *Candidate) { c.Base = c.Head }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { checkReminedMismatch(t, tc.mutate) })
	}
}

func checkReminedMismatch(t *testing.T, mutate func(*Candidate)) {
	t.Helper()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	runReplayOK(t, f.request(t, nil))
	f.rewriteMine(t, func(doc *MineDoc) { editCandidate(t, doc, replayRowPRs[0], mutate) })
	ref := runReplayRefusal(t, f.request(t, nil))
	if ref.Code != runMismatchCode {
		t.Fatalf("code = %q, want %q (%s)", ref.Code, runMismatchCode, ref.Message)
	}
	if got := f.launches(t); got != 2 {
		t.Errorf("launches = %d; a refused resume must not launch again", got)
	}
}

func TestReplayResumeRedoesALostBundle(t *testing.T) {
	t.Parallel()
	tests := []struct {
		lose func(t *testing.T, bundle string)
		name string
	}{
		{name: "bundle", lose: func(t *testing.T, bundle string) {
			t.Helper()
			if err := os.RemoveAll(bundle); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "findings", lose: func(t *testing.T, bundle string) {
			t.Helper()
			if err := os.Remove(filepath.Join(bundle, "findings.json")); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { checkRedone(t, tc.lose) })
	}
}

func checkRedone(t *testing.T, lose func(*testing.T, string)) {
	t.Helper()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	runReplayOK(t, f.request(t, nil))
	lose(t, f.bundlePath(1))
	data := runReplayOK(t, f.request(t, nil)).Data
	if got := f.launches(t); got != 3 {
		t.Errorf("launches = %d; a lost bundle must be replayed again", got)
	}
	if data.PRs[0].Status != statusOKCode || data.PRs[0].CostUSD == nil {
		t.Errorf("redone row = %+v, want a recorded priced review", data.PRs[0])
	}
	if _, err := os.Stat(filepath.Join(f.bundlePath(1), "findings.json")); err != nil {
		t.Errorf("the redone review recorded nothing: %v", err)
	}
}

func TestReplayStopsAtMaxReviews(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	data := runReplayOK(t, f.request(t, func(r *ReplayRequest) { r.MaxReviewsRaw = "1" })).Data
	if data.StopReason != stopMaxReviews {
		t.Errorf("stop reason = %q, want %q", data.StopReason, stopMaxReviews)
	}
	if len(data.PRs) != 1 || f.launches(t) != 1 {
		t.Errorf("rows = %d launches = %d; want exactly the capped one", len(data.PRs), f.launches(t))
	}
}

func TestReplayStopsWhenTheNextReviewWouldCrossTheBudget(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	data := runReplayOK(t, f.request(t, func(r *ReplayRequest) { r.BudgetRaw = "1" })).Data
	if data.StopReason != stopBudgetUSD {
		t.Errorf("stop reason = %q, want %q", data.StopReason, stopBudgetUSD)
	}
	if len(data.PRs) != 1 || f.launches(t) != 1 {
		t.Errorf("rows = %d launches = %d; want one review then the stop", len(data.PRs), f.launches(t))
	}
	if data.Budgets.SpentUSD == nil || *data.Budgets.SpentUSD != 0.6 {
		t.Errorf("spent = %v, want the 0.6 the one review reported", data.Budgets.SpentUSD)
	}
}

func TestReplayStopsOnTheMedianProjection(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.rewriteMine(t, func(doc *MineDoc) { repeatCandidates(doc, 4) })
	f.plant(t, "write", "0.1,0.5,1.0")
	data := runReplayOK(t, f.request(t, func(r *ReplayRequest) { r.BudgetRaw = "1" })).Data
	if data.StopReason != stopBudgetUSD {
		t.Errorf("stop reason = %q, want %q", data.StopReason, stopBudgetUSD)
	}
	if len(data.PRs) != 3 || f.launches(t) != 3 {
		t.Errorf("rows = %d launches = %d; the median must let the third review run", len(data.PRs), f.launches(t))
	}
	if data.Budgets.SpentUSD == nil || *data.Budgets.SpentUSD != 1.6 {
		t.Errorf("spent = %v, want the 1.6 the three reviews reported", data.Budgets.SpentUSD)
	}
}

func TestReplayWatchdogTimeoutIsAgentTimeout(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "sleep", "")
	data := runReplayOK(t, f.request(t, func(r *ReplayRequest) { r.TimeoutRaw = "5" })).Data
	if data.StopReason != stopCompleteCode || len(data.PRs) != len(replayRowPRs) {
		t.Fatalf("stop reason = %q rows = %d; want a timeout row per candidate", data.StopReason, len(data.PRs))
	}
	for i, row := range data.PRs {
		if row.Status != agentTimeoutCode {
			t.Errorf("row %d status = %q, want %q", i+1, row.Status, agentTimeoutCode)
		}
	}
	if detail := storedPR(t, f, 1).Detail; !strings.Contains(detail, "ran past the 5s watchdog and was killed") {
		t.Errorf("row 1 detail = %q, want the watchdog's kill message", detail)
	}
}

func TestReplayRecordsPerPRFailureAndRetriesIt(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "exit", "")
	failed := runReplayOK(t, f.request(t, nil)).Data
	checkFailedRun(t, f, failed)
	checkNoLeftoverCheckouts(t, f)
	f.plant(t, "write", "0.6")
	checkRetriedRun(t, f, runReplayOK(t, f.request(t, nil)).Data)
}

func checkFailedRun(t *testing.T, f *replayFixture, failed *ReplayData) {
	t.Helper()
	if failed.StopReason != stopCompleteCode {
		t.Errorf("stop reason = %q; a failed review is not the run's refusal", failed.StopReason)
	}
	if len(failed.PRs) != len(replayRowPRs) {
		t.Fatalf("rows = %d, want one per candidate", len(failed.PRs))
	}
	for i, row := range failed.PRs {
		checkFailedRow(t, i, row)
	}
	if failed.Budgets.SpentUSD != nil || failed.Budgets.Unpriced != 2 {
		t.Errorf("budgets = %+v; two unpriced failures are unknown spend, not zero", failed.Budgets)
	}
	checkStoredFailure(t, f)
}

func checkStoredFailure(t *testing.T, f *replayFixture) {
	t.Helper()
	if stored := storedPR(t, f, 1); stored.Status != agentFailedCode || stored.Detail == "" {
		t.Errorf("stored row = %+v; want the failure and its detail", stored)
	}
}

func checkFailedRow(t *testing.T, i int, row ReplayPR) {
	t.Helper()
	if row.Status != agentFailedCode {
		t.Errorf("row %d status = %q, want %q", i, row.Status, agentFailedCode)
	}
	if row.CostUSD != nil || row.Bundle == "" {
		t.Errorf("row %d = %+v; want its bundle kept and no price", i, row)
	}
}

func checkRetriedRun(t *testing.T, f *replayFixture, retried *ReplayData) {
	t.Helper()
	if got := f.launches(t); got != 4 {
		t.Errorf("launches = %d; want the two failures and the two retries", got)
	}
	for i, row := range retried.PRs {
		if row.Status != statusOKCode || row.CostUSD == nil {
			t.Errorf("retried row %d = %+v; want a recorded priced review", i, row)
		}
	}
}

func TestReplayPerPRCheckoutFailureContinues(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.rewriteMine(t, func(doc *MineDoc) {
		editCandidate(t, doc, replayRowPRs[0], func(c *Candidate) {
			c.Head = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
		})
	})
	f.plant(t, "write", "0.6")
	data := runReplayOK(t, f.request(t, nil)).Data
	if data.StopReason != stopCompleteCode {
		t.Errorf("stop reason = %q, want the run to continue past one bad candidate", data.StopReason)
	}
	if len(data.PRs) != len(replayRowPRs) {
		t.Fatalf("rows = %d, want both candidates", len(data.PRs))
	}
	if data.PRs[0].Status != checkoutFailCode || data.PRs[0].Bundle != "" {
		t.Errorf("row 1 = %+v; want a %s row with no bundle", data.PRs[0], checkoutFailCode)
	}
	if data.PRs[1].Status != statusOKCode {
		t.Errorf("row 2 = %+v; want the second candidate to replay", data.PRs[1])
	}
	checkNoLeftoverCheckouts(t, f)
}

func TestReplayPerPRBundleFailureContinues(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.rewriteMine(t, func(doc *MineDoc) {
		editCandidate(t, doc, replayRowPRs[0], func(c *Candidate) {
			c.Base = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
		})
	})
	f.plant(t, "write", "0.6")
	data := runReplayOK(t, f.request(t, nil)).Data
	if data.StopReason != stopCompleteCode {
		t.Errorf("stop reason = %q, want the run to continue past one bad candidate", data.StopReason)
	}
	if len(data.PRs) != len(replayRowPRs) {
		t.Fatalf("rows = %d, want both candidates", len(data.PRs))
	}
	if data.PRs[0].Status != badRangeCode || data.PRs[0].Bundle != "" {
		t.Errorf("row 1 = %+v; want a %s row with no bundle", data.PRs[0], badRangeCode)
	}
	if data.PRs[1].Status != statusOKCode {
		t.Errorf("row 2 = %+v; want the second candidate to replay", data.PRs[1])
	}
	checkNoLeftoverCheckouts(t, f)
}

type gitGone struct {
	inner core.Commander
	fired bool
}

func (g *gitGone) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if slices.Contains(cmd.Argv, gitWorktree) && slices.Contains(cmd.Argv, gitWorktreeAdd) {
		g.fired = true
		return core.Result{}, &core.MissingToolError{Tool: "git"}
	}
	return g.inner.Run(ctx, cmd)
}

func TestReplayMissingGitStopsTheWalk(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	cmdr := &gitGone{inner: f.runner()}
	ref := runReplayRefusal(t, f.request(t, func(r *ReplayRequest) { r.Runtime.Commander = cmdr }))
	if !cmdr.fired {
		t.Fatal("the replay never reached the checkout")
	}
	if ref.Code != checkoutFailCode || !strings.Contains(ref.Message, "needs git on PATH") {
		t.Fatalf("refusal = %s: %s; want the missing-git stop", ref.Code, ref.Message)
	}
	if got := f.launches(t); got != 0 {
		t.Errorf("launches = %d; a run without git must not start an agent", got)
	}
}

func TestReplayCancelReportsTheReplayVerb(t *testing.T) {
	t.Parallel()
	t.Run("pre-flight", checkCancelBeforeTheWalk)
	t.Run("during the checkout", checkCancelDuringTheCheckout)
	t.Run("during the review", checkCancelDuringTheReview)
	t.Run("before the record", checkCancelBeforeTheRecord)
	t.Run("between reviews", checkCancelBetweenReviews)
}

func checkCancelBeforeTheWalk(t *testing.T) {
	t.Helper()
	f := newReplayFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmdr := &cancelAfter{
		inner: f.runner(), cancel: cancel,
		stop: func(cmd *core.Command) bool { return slices.Contains(cmd.Argv, "--show-toplevel") },
	}
	_, ref := RunReplay(ctx, f.request(t, func(r *ReplayRequest) { r.Runtime.Commander = cmdr }))
	checkReplayCancel(t, cmdr, ref)
}

func checkCancelDuringTheCheckout(t *testing.T) {
	t.Helper()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmdr := &cancelAfter{
		inner: f.runner(), cancel: cancel,
		stop: func(cmd *core.Command) bool {
			return slices.Contains(cmd.Argv, gitWorktree) && slices.Contains(cmd.Argv, gitWorktreeAdd)
		},
	}
	_, ref := RunReplay(ctx, f.request(t, func(r *ReplayRequest) { r.Runtime.Commander = cmdr }))
	checkReplayCancel(t, cmdr, ref)
	if got := f.launches(t); got != 0 {
		t.Errorf("launches = %d; a canceled checkout must not start an agent", got)
	}
	checkNoLeftoverCheckouts(t, f)
}

func checkCancelDuringTheReview(t *testing.T) {
	t.Helper()
	f := newReplayFixture(t)
	f.plant(t, "sleep", "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmdr := &cancelOnceLaunched{inner: f.runner(), cancel: cancel, log: f.log}
	_, ref := RunReplay(ctx, f.request(t, func(r *ReplayRequest) { r.Runtime.Commander = cmdr }))
	checkReplayCancelText(t, ref)
	if got := f.launches(t); got != 1 {
		t.Errorf("launches = %d; the canceled review is the only one", got)
	}
	checkNoLeftoverCheckouts(t, f)
}

type cancelOnceLaunched struct {
	inner  core.Commander
	cancel context.CancelFunc
	log    string
}

func (c *cancelOnceLaunched) SimulatesProcesses() bool { return !core.StartsHostProcesses(c.inner) }

func (c *cancelOnceLaunched) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if len(cmd.Argv) == 0 || filepath.Base(cmd.Argv[0]) != "claude" {
		return c.inner.Run(ctx, cmd)
	}
	returned := make(chan struct{})
	var watch sync.WaitGroup
	watch.Go(func() { cancelOnLine(c.log, c.cancel, returned) })
	defer watch.Wait()
	defer close(returned)
	return c.inner.Run(ctx, cmd)
}

func cancelOnLine(path string, cancel context.CancelFunc, returned <-chan struct{}) {
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if raw, err := os.ReadFile(path); err == nil && bytes.ContainsRune(raw, '\n') {
			cancel()
			return
		}
		select {
		case <-returned:
			return
		case <-tick.C:
		}
	}
}

type agentRan struct {
	inner core.Commander
	ran   bool
}

func (a *agentRan) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if len(cmd.Argv) > 0 && filepath.Base(cmd.Argv[0]) == "claude" {
		a.ran = true
	}
	return a.inner.Run(ctx, cmd)
}

func checkCancelBeforeTheRecord(t *testing.T) {
	t.Helper()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmdr := &agentRan{inner: f.runner()}
	req := f.request(t, func(r *ReplayRequest) { r.Runtime.Commander = cmdr })
	clock := req.Runtime.Now
	req.Runtime.Now = func() time.Time {
		if cmdr.ran {
			cancel()
		}
		return clock()
	}
	_, ref := RunReplay(ctx, req)
	checkReplayCancelText(t, ref)
	if got := f.launches(t); got != 1 {
		t.Errorf("launches = %d; the cancel lands after the first review", got)
	}
	if _, err := os.Stat(filepath.Join(f.repo.dir, ".verdict", "backtest", replayTestRun, "prs")); !os.IsNotExist(err) {
		t.Errorf("the canceled record left a resume row naming the record verb: %v", err)
	}
	checkNoLeftoverCheckouts(t, f)
}

func checkCancelBetweenReviews(t *testing.T) {
	t.Helper()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmdr := &cancelAfter{
		inner: f.runner(), cancel: cancel,
		stop: func(cmd *core.Command) bool {
			return slices.Contains(cmd.Argv, "remove") && pathExists(cmd.Argv[len(cmd.Argv)-1])
		},
	}
	_, ref := RunReplay(ctx, f.request(t, func(r *ReplayRequest) { r.Runtime.Commander = cmdr }))
	checkReplayCancel(t, cmdr, ref)
	if got := f.launches(t); got != 1 {
		t.Errorf("launches = %d; the cancel lands after the first review", got)
	}
	checkNoLeftoverCheckouts(t, f)
}

func checkReplayCancel(t *testing.T, cmdr *cancelAfter, ref *core.RefusalError) {
	t.Helper()
	if !cmdr.fired {
		t.Fatal("the cancel never fired")
	}
	checkReplayCancelText(t, ref)
}

func checkReplayCancelText(t *testing.T, ref *core.RefusalError) {
	t.Helper()
	if ref == nil || ref.Code != canceledCode {
		t.Fatalf("refusal = %+v; want canceled", ref)
	}
	if ref.Message != "canceled before backtest replay completed" {
		t.Errorf("cancel message = %q, want the replay verb", ref.Message)
	}
}

func pathExists(path string) bool {
	_, err := os.Stat(filepath.FromSlash(path))
	return err == nil
}

func TestReplayMissingAgentStopsTheRun(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.pathWithoutAgents(t)
	ref := runReplayRefusal(t, f.request(t, nil))
	if ref.Code != agentMissingCode {
		t.Fatalf("code = %q, want %q (%s)", ref.Code, agentMissingCode, ref.Message)
	}
	if _, err := os.Stat(filepath.Join(f.repo.dir, ".verdict", "backtest", replayTestRun, "prs")); !os.IsNotExist(err) {
		t.Errorf("a stopped run wrote resume records: %v", err)
	}
}

func TestReplayStopsOnALinkedSeed(t *testing.T) {
	t.Parallel()
	requireHostSandbox(t)
	f := newReplayFixture(t)
	f.plant(t, "write", "")
	home := t.TempDir()
	plantLinkedPiLogin(t, home)
	f.setEnv("HOME", home)
	plantFakeBinary(t, filepath.Join(f.agentPath(), "pi"))
	addProbeTools(t, f)
	ref := runReplayRefusal(t, f.request(t, piWithSeeding(f)))
	if ref.Code != "seed-path-unsafe" {
		t.Fatalf("code = %q, want seed-path-unsafe (%s)", ref.Code, ref.Message)
	}
	if got := f.launches(t); got != 0 {
		t.Errorf("launches = %d, want 0", got)
	}
	if _, err := os.Stat(filepath.Join(f.repo.dir, ".verdict", "backtest", replayTestRun, "prs")); !os.IsNotExist(err) {
		t.Errorf("a stopped run wrote resume records: %v", err)
	}
}

func TestReplayStopsOnAnAgentNeedingAnOptIn(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "write", "")
	plantFakeBinary(t, filepath.Join(f.agentPath(), "crush"))
	ref := runReplayRefusal(t, f.request(t, func(r *ReplayRequest) { r.Agent = "crush" }))
	if ref.Code != "agent-runs-code" {
		t.Fatalf("code = %q, want agent-runs-code (%s)", ref.Code, ref.Message)
	}
	if _, err := os.Stat(filepath.Join(f.repo.dir, ".verdict", "backtest", replayTestRun, "prs")); !os.IsNotExist(err) {
		t.Errorf("a stopped run wrote resume records: %v", err)
	}
}

func TestReplayStopsOnAnAgentWithAShell(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "write", "")
	plantFakeBinary(t, filepath.Join(f.agentPath(), "codex"))
	ref := runReplayRefusal(t, f.request(t, func(r *ReplayRequest) { r.Agent = "codex" }))
	if ref.Code != "agent-has-shell" {
		t.Fatalf("code = %q, want agent-has-shell (%s)", ref.Code, ref.Message)
	}
	if got := f.launches(t); got != 0 {
		t.Errorf("launches = %d, want 0", got)
	}
}

func TestReplayStopsOnTheSandboxPolicy(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "write", "")
	f.setEnv("PI_CODING_AGENT_DIR", "gone"+string(filepath.Separator)+".."+string(filepath.Separator)+"x")
	plantFakeBinary(t, filepath.Join(f.agentPath(), "pi"))
	ref := runReplayRefusal(t, f.request(t, func(r *ReplayRequest) { r.Agent = "pi" }))
	if ref.Code != "review-sandbox-unavailable" {
		t.Fatalf("code = %q, want review-sandbox-unavailable (%s)", ref.Code, ref.Message)
	}
	if got := f.launches(t); got != 0 {
		t.Errorf("launches = %d, want 0", got)
	}
	if _, err := os.Stat(filepath.Join(f.repo.dir, ".verdict", "backtest", replayTestRun, "prs")); !os.IsNotExist(err) {
		t.Errorf("a stopped run wrote resume records: %v", err)
	}
}

func requireHostSandbox(t *testing.T) {
	t.Helper()
	switch runtime.GOOS {
	case "darwin":
		if _, err := os.Stat(hostsandbox.SandboxExecPath); err != nil {
			testenv.SkipMechanismf(t, "sandbox-exec is not present: %v", err)
		}
	case "linux":
		if err := testenv.BwrapProbe(t.Context()); err != nil {
			testenv.SkipMechanismf(t, "bubblewrap cannot run here: %v", err)
		}
	}
}

func addProbeTools(t *testing.T, f *replayFixture) {
	t.Helper()
	dirs := []string{f.agentPath()}
	for _, name := range []string{"bash", "true", "mktemp", "rm"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatalf("%s is not installed: %v", name, err)
		}
		if dir := filepath.Dir(path); !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	f.setEnv("PATH", strings.Join(dirs, string(os.PathListSeparator)))
}

func plantLinkedPiLogin(t *testing.T, home string) {
	t.Helper()
	agent := filepath.Join(home, ".pi", "agent")
	if err := os.MkdirAll(agent, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "real.json"), []byte("login"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.json", filepath.Join(agent, "auth.json")); err != nil {
		t.Fatal(err)
	}
}

func piWithSeeding(f *replayFixture) func(*ReplayRequest) {
	return func(r *ReplayRequest) {
		r.Agent = "pi"
		look := r.LookPath
		r.LookPath = func(name string) (string, error) {
			if name == hostsandbox.BwrapTool || name == hostsandbox.SandboxExecPath {
				return exec.LookPath(name)
			}
			return look(name)
		}
		r.Runtime.Commander = realProcesses{f.runner()}
	}
}

type realProcesses struct{ core.Commander }

func TestReplayUnpricedReviewReportsUnknownSpend(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "write", "")
	data := runReplayOK(t, f.request(t, nil)).Data
	if data.Budgets.SpentUSD != nil || data.Budgets.Unpriced != 2 {
		t.Errorf("budgets = %+v; want two unpriced reviews and no total", data.Budgets)
	}
	if !slices.Contains(f.rec.lines, "spend: unknown over 2 reviews (all unpriced)") {
		t.Errorf("human lines = %q; want the unknown spend footer", f.rec.lines)
	}
}

func TestReplayPassThroughReachesTheAgent(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	runReplayOK(t, f.request(t, func(r *ReplayRequest) { r.PassThrough = []string{"--model", "fast"} }))
	lines := f.launchLines(t)
	if lines[0][2] != "claude -p --output-format json --disallowedTools=Bash,PowerShell,LSP,WebFetch,WebSearch --setting-sources=user --strict-mcp-config "+
		"--permission-mode default --allowedTools=Edit(./.verdict/state/local-bt-1-ra/**/*.json) --model fast" {
		t.Errorf("agent argv = %q; want the cost asked for, the restriction, the bundle grant, then the pass-through", lines[0][2])
	}
}

func TestReplayHumanOutput(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	runReplayOK(t, f.request(t, nil))
	want := []string{
		"backtest replay ra  (agent claude, max 10 reviews, no budget, timeout 300s)",
		"  1  #2  local-bt-1-ra  ok  $0.60",
		"  2  #1  local-bt-2-ra  ok  $0.60",
		"stopped: complete",
		"spend: $1.20 over 2 reviews",
		"not citable — SZZ-derived: a replay grades a blame-derived guess, not a verified defect",
	}
	if !slices.Equal(f.rec.lines, want) {
		t.Errorf("human lines =\n%s\nwant\n%s", strings.Join(f.rec.lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestReplayPlantIsolatesPathFromHostAgents(t *testing.T) {
	ran := plantHostDecoy(t)
	t.Run("a dangling planted agent refuses", func(t *testing.T) { checkDanglingPlantRefuses(t, ran) })
	t.Run("a valid planted agent wins", func(t *testing.T) { checkValidPlantWins(t, ran) })
}

func plantHostDecoy(t *testing.T) string {
	t.Helper()
	hostBin := t.TempDir()
	ran := filepath.Join(hostBin, "decoy-ran")
	decoy := "#!/bin/sh\necho ran >> " + shellQuote(ran) + "\nexit 1\n"
	if err := os.WriteFile(filepath.Join(hostBin, "claude"), []byte(decoy), 0o755); err != nil {
		t.Fatal(err)
	}
	settleForks()
	t.Setenv("PATH", hostBin+string(os.PathListSeparator)+pathWithoutAgentEntries(os.Getenv("PATH")))
	if _, err := exec.LookPath("claude"); err != nil {
		t.Fatalf("the decoy must be the claude on the process PATH: %v", err)
	}
	return ran
}

func checkDanglingPlantRefuses(t *testing.T, ran string) {
	t.Helper()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	plantedClaude := filepath.Join(f.agentPath(), "claude")
	if err := os.Remove(plantedClaude); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "unlinked-test-binary"), plantedClaude); err != nil {
		t.Fatal(err)
	}
	ref := runReplayRefusal(t, f.request(t, nil))
	if ref.Code != agentMissingCode {
		t.Fatalf("code = %q, want %q (%s)", ref.Code, agentMissingCode, ref.Message)
	}
	if got := f.launches(t); got != 0 {
		t.Errorf("launches = %d, want 0", got)
	}
	checkDecoyIdle(t, ran)
}

func checkValidPlantWins(t *testing.T, ran string) {
	t.Helper()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	data := runReplayOK(t, f.request(t, nil)).Data
	if got := f.launches(t); got != len(replayRowPRs) {
		t.Errorf("launches = %d, want one planted launch per candidate", got)
	}
	for i, row := range data.PRs {
		if row.Status != statusOKCode {
			t.Errorf("row %d status = %q, want ok", i+1, row.Status)
		}
	}
	checkDecoyIdle(t, ran)
}

func checkDecoyIdle(t *testing.T, ran string) {
	t.Helper()
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("the host claude on the process PATH ran: %v", err)
	}
}

func pathWithoutAgentEntries(path string) string {
	var keep []string
	for _, dir := range filepath.SplitList(path) {
		if _, err := lookPathIn(dir, "claude"); err != nil {
			keep = append(keep, dir)
		}
	}
	return strings.Join(keep, string(os.PathListSeparator))
}

func shellQuote(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'"
}

func (f *replayFixture) agentPath() string {
	for _, kv := range f.environ() {
		if value, ok := strings.CutPrefix(kv, "PATH="); ok {
			return value
		}
	}
	return ""
}

func TestReplayPlantMaterializesUnlinkedTestBinary(t *testing.T) {
	t.Parallel()
	const childPath = "VERDICT_TEST_UNLINK_EXE"
	if exe := os.Getenv(childPath); exe != "" {
		assertReplayAfterUnlink(t, exe)
		return
	}
	exe := filepath.Join(t.TempDir(), "unlink.test")
	plantFakeBinary(t, exe)
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestReplayPlantMaterializesUnlinkedTestBinary$")
	cmd.Env = testenv.Base(map[string]string{childPath: exe})
	cmd.WaitDelay = time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("unlinked executable child: %v\n%s", err, out)
	}
}

func assertReplayAfterUnlink(t *testing.T, exe string) {
	t.Helper()
	f := newReplayFixture(t)
	f.plant(t, "write", "0.6")
	plantedClaude := filepath.Join(f.agentPath(), "claude")
	if err := os.Remove(plantedClaude); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	plantFakeBinary(t, plantedClaude)
	data := runReplayOK(t, f.request(t, nil)).Data
	if got := f.launches(t); got != 2 {
		t.Fatalf("launches = %d, want 2", got)
	}
	for i, row := range data.PRs {
		if row.Status != "ok" {
			t.Errorf("row %d status = %q, want ok", i+1, row.Status)
		}
	}
}

func TestReplayPlantAlwaysMaterializes(t *testing.T) {
	t.Parallel()
	dst := filepath.Join(t.TempDir(), "claude")
	plantFakeBinary(t, dst)
	info, err := os.Lstat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("agent mode = %v, want regular file", info.Mode())
	}
}

func TestReplayCheckoutRunsNoRepoCode(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	code := testkit.ArmRepoCode(t, f.repo.dir)
	code.Worktrees(t, f.repo.dir)
	f.plant(t, "write", "0.6")
	runReplayOK(t, f.request(t, nil))
	if ran := code.Ran(t); len(ran) > 0 {
		t.Errorf("replay ran repository-controlled code: %q", ran)
	}
}

func (*gitGone) SimulatesProcesses() bool { return true }

func (*agentRan) SimulatesProcesses() bool { return true }
