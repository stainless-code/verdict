package loopcore

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	fetchcore "github.com/stainless-code/verdict/internal/core/fetch"
	"github.com/stainless-code/verdict/internal/core/reviewflow"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
	"github.com/stainless-code/verdict/internal/testenv"
	"github.com/stainless-code/verdict/internal/testkit"
)

// agentBinary is the catalog row the integration loop launches. No binary by
// that name runs: agentCommander answers its spawns in-process.
const agentBinary = "claude"

// agentCommander is the AgentCommander of an integration loop: it plays the
// agent for the review and fix spawns and hands every other process (the
// verify command, git) to the production watchdog.
type agentCommander struct {
	t      *testing.T
	costAt string
	// severity is the finding's severity; "" is important.
	severity string
	// stands is where a host process that names no directory starts; "" is
	// the test process's own.
	stands string
	spawns []string
	argvs  [][]string
	// dirs is each agent spawn's working directory, beside spawns.
	dirs           []string
	fixExit        int
	reviews        int
	datedCost      bool
	fixNeverStarts bool
	repairFirst    bool
	repairNoCost   bool
	measured       bool
	selfReportToo  bool
	brokenOutput   bool
	reportFixCost  bool
	// fixCapped makes the fix run, then fail with the capture-cap error.
	fixCapped bool
	// rejectUsage makes the agent refuse the structured-output flag.
	rejectUsage bool
	// coverageLate omits coverage[] from the first review attempt, as the
	// live opencode probe did.
	coverageLate bool
	// followsProcedure attests coverage only when the bundle's procedure.md
	// asks for it, the way an agent following its handoff does.
	followsProcedure bool
}

// measuredResult is the json result a measured spawn prints.
func measuredResult(usd string) string {
	return `{"type":"result","subtype":"success","is_error":false,"num_turns":4,"result":"done",` +
		`"session_id":"s","total_cost_usd":` + usd + `}`
}

// flowNow is the integration clock: one fixed instant inside one month, so
// the receipts and the month-to-date scans can never straddle a boundary.
func flowNow() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) }

// errNeverStarted is the commander's start failure: the fix process never
// existed. errCapped is a failure after a fix process ran.
var (
	errNeverStarted = &core.StartError{Err: errors.New("exec: no such file")}
	errCapped       = &core.OutputCappedError{}
)

var (
	reviewPath = regexp.MustCompile(`(?:Write (\S+review\.json) FIRST with \{|Update (\S+review\.json) in place:)`)
	hunkHeader = regexp.MustCompile(`^@@ [^+]*\+(\d+)(?:,(\d+))? @@`)
)

func (a *agentCommander) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if len(cmd.Argv) == 0 || cmd.Argv[0] != agentBinary {
		return hostRun(ctx, startedIn(a.stands, cmd))
	}
	a.argvs = append(a.argvs, cmd.Argv)
	if a.rejectUsage && slices.Contains(cmd.Argv, "--output-format") {
		return core.Result{ExitCode: 2, Stdout: "error: unknown option '--output-format'\n"}, nil
	}
	directive := cmd.Argv[len(cmd.Argv)-1]
	if m := reviewPath.FindStringSubmatch(directive); m != nil {
		a.spawns = append(a.spawns, "review")
		a.dirs = append(a.dirs, cmd.Dir)
		a.review(cmd.Dir, m[1]+m[2])
		return core.Result{Stdout: a.stdout("0.1")}, nil
	}
	if a.fixNeverStarts {
		return core.Result{}, errNeverStarted
	}
	a.spawns = append(a.spawns, "fix")
	a.dirs = append(a.dirs, cmd.Dir)
	a.fix(cmd.Dir, directive)
	if a.fixCapped {
		return core.Result{}, errCapped
	}
	return core.Result{ExitCode: a.fixExit, Stdout: a.stdout("0.3")}, nil
}

// hostRun runs a process that is not the agent under the production watchdog.
// A git helper loses the context's deadline and keeps its cancel: once a
// deadline exists the watchdog notices a finished child only at its next
// one-second poll, and the loop's timeout would add that second to each of the
// verify snapshot's git calls in every leg. The verify command keeps both.
//
// This works around the watchdog latency bug in Linear STA-564: remove
// hostRun's git branch when that fix lands.
func hostRun(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if len(cmd.Argv) > 0 && cmd.Argv[0] == "git" {
		unbudgeted, cancel := context.WithCancel(context.WithoutCancel(ctx))
		defer cancel()
		defer context.AfterFunc(ctx, cancel)()
		ctx = unbudgeted
	}
	return coreexec.Watchdog{}.Run(ctx, cmd)
}

// startedIn is cmd, started in dir when it names no directory of its own.
func startedIn(dir string, cmd *core.Command) *core.Command {
	if cmd.Dir != "" {
		return cmd
	}
	pinned := *cmd
	pinned.Dir = dir
	return &pinned
}

// stationed is the fetch commander of a loop standing in dir.
type stationed struct {
	inner fetchcore.Commander
	dir   string
}

func (s stationed) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	return s.inner.Run(ctx, startedIn(s.dir, cmd))
}

func (s stationed) LookPath(tool string) error { return s.inner.LookPath(tool) }

// stdout is a spawn's captured output: the measured json result, or nothing.
func (a *agentCommander) stdout(usd string) string {
	switch {
	case a.brokenOutput:
		return measuredResult(usd)[:40]
	case !a.measured:
		return ""
	}
	return measuredResult(usd)
}

func (a *agentCommander) LookPath(string) error { return nil }

// review writes the review of the fetched diff: the changed line is a finding
// until it is fixed, then a clean review with one receipt per hunk. It prices
// itself in cost.json in the prompt's own schema-2 shape — undated, the total
// at the root — unless the leg asks for the legacy dated record.
func (a *agentCommander) review(checkout, artifact string) {
	if !filepath.IsAbs(artifact) {
		artifact = filepath.Join(checkout, artifact)
	}
	dir := filepath.Dir(artifact)
	a.reviews++
	findings, receipts := a.findings(checkout), hunkReceipts(a.t, dir)
	// A review whose findings are all below the approval tier still owes its
	// reading receipts.
	if findings != "[]" && a.severity != "informational" {
		receipts = "[]"
	}
	write(a.t, artifact, `{"schema_version":"1","summary":"Reviewed the notes change.","findings":`+findings+
		a.coverage(dir)+`,"receipts":`+receipts+`}`)
	if (a.measured && !a.selfReportToo) || (a.repairNoCost && a.reviews == 2) {
		return
	}
	write(a.t, filepath.Join(dir, "cost.json"), a.costRecord())
}

// coverage is the review's attestation field, absent from a first attempt
// the leg makes late.
func (a *agentCommander) coverage(dir string) string {
	if a.followsProcedure {
		return a.askedCoverage(dir)
	}
	if a.coverageLate && a.reviews == 1 {
		return ""
	}
	return `,"coverage":[{"file":"notes.txt","ranges":"1-3"}]`
}

// askedCoverage is the attestation the bundle's procedure.md asks for —
// every changed file whole, [] when nothing changed — or none when it asks
// for none.
func (a *agentCommander) askedCoverage(dir string) string {
	procedure, err := os.ReadFile(filepath.Join(dir, "procedure.md"))
	if err != nil {
		a.t.Errorf("read procedure.md: %v", err)
	}
	if !strings.Contains(string(procedure), "top-level `coverage[]` holds `{\"file\":\"<path>\",\"ranges\":\"all\"}` per changed file, `[]` if none") {
		return ""
	}
	if diff, err := os.ReadFile(filepath.Join(dir, "full.diff")); err != nil || len(diff) == 0 {
		return `,"coverage":[]`
	}
	return `,"coverage":[{"file":"notes.txt","ranges":"all"}]`
}

// findings is the review's finding list: the changed line until it is
// fixed, quoting a line the diff lacks on a first attempt the leg repairs.
func (a *agentCommander) findings(checkout string) string {
	notes, err := os.ReadFile(filepath.Join(checkout, "notes.txt"))
	if err != nil {
		a.t.Errorf("read notes: %v", err)
	}
	if !strings.Contains(string(notes), "new line") {
		return "[]"
	}
	quote := "new line"
	if a.repairFirst && a.reviews == 1 {
		quote = "a line the diff never had"
	}
	severity := a.severity
	if severity == "" {
		severity = "important"
	}
	return `[{"path":"notes.txt","line":2,"side":"RIGHT","claim":"Incorrect line.","quote":"` + quote + `",` +
		`"confidence":"high","severity":"` + severity + `","rigor":"walked"}]`
}

// costRecord is the review's cost.json: the prompt's undated schema-2
// record, or the dated record the leg asks for.
func (a *agentCommander) costRecord() string {
	if !a.datedCost {
		return `{"schema_version":"2","effort":"standard","run":"loop","models":[{"name":"m","input_tokens":1,` +
			`"output_tokens":1}],"lenses":[],"group_costs":[],"est_usd":0.1}`
	}
	at := core.NowUTC(flowNow())
	if a.costAt != "" {
		at = a.costAt
	}
	return `{"at":"` + at + `","est_usd":0.1}`
}

// fix rewrites the line, declares the verify command, and optionally reports
// its spend at the paths the directive names.
func (a *agentCommander) fix(checkout, directive string) {
	write(a.t, filepath.Join(checkout, "notes.txt"), "top\nfixed line\nbottom\n")
	write(a.t, directiveLine(a.t, directive, "patch.json: "), `{"verifyCmd":"grep -q fixed notes.txt"}`)
	if a.reportFixCost {
		write(a.t, directiveLine(a.t, directive, "fix-cost.json: "), `{"est_usd":0.3}`)
	}
}

// directiveLine reads the path the directive's context block names.
func directiveLine(t *testing.T, directive, prefix string) string {
	t.Helper()
	for line := range strings.SplitSeq(directive, "\n") {
		if path, ok := strings.CutPrefix(line, prefix); ok {
			return path
		}
	}
	t.Errorf("directive names no %q line", prefix)
	return filepath.Join(t.TempDir(), "missing")
}

// hunkReceipts is one reading receipt per changed hunk the bundle lists,
// quoting the first line the hunk carries on its new side — what an agent
// reading the fetched diff attests.
func hunkReceipts(t *testing.T, dir string) string {
	t.Helper()
	want := map[string]bool{}
	raw, err := os.ReadFile(filepath.Join(dir, "hunks.tsv"))
	if err != nil {
		t.Errorf("read hunks.tsv: %v", err)
	}
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		want[line] = true
	}
	body, err := json.Marshal(diffReceipts(t, filepath.Join(dir, "full.diff"), want))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// receipt is one reading receipt: the hunk key and its quoted line.
type receipt struct {
	Hunk  string `json:"hunk"`
	Quote string `json:"quote"`
}

// diffReceipts walks the diff and quotes the first new-side line of every
// wanted hunk.
func diffReceipts(t *testing.T, path string, want map[string]bool) []receipt {
	t.Helper()
	diff, err := os.Open(path)
	if err != nil {
		t.Fatalf("open full.diff: %v", err)
	}
	defer func() { _ = diff.Close() }()
	w := &diffWalk{t: t, want: want}
	scan := bufio.NewScanner(diff)
	for scan.Scan() {
		w.step(scan.Text())
	}
	return w.out
}

// diffWalk is the per-line state of one diff walk.
type diffWalk struct {
	t    *testing.T
	want map[string]bool
	file string
	key  string
	out  []receipt
}

// step reads one diff line: a file header, a hunk header, or a hunk line.
func (w *diffWalk) step(line string) {
	if p, ok := strings.CutPrefix(line, "+++ b/"); ok {
		w.file = p
		return
	}
	if m := hunkHeader.FindStringSubmatch(line); m != nil {
		w.key = hunkKey(w.t, w.file, m[1], m[2])
		return
	}
	if w.want[w.key] && (strings.HasPrefix(line, "+") || strings.HasPrefix(line, " ")) {
		w.out = append(w.out, receipt{Hunk: w.key, Quote: strings.ReplaceAll(line[1:], "\t", " ")})
		w.key = ""
	}
}

// hunkKey is hunks.tsv's key for one hunk header's new side.
func hunkKey(t *testing.T, file, startRaw, spanRaw string) string {
	t.Helper()
	start, err := strconv.Atoi(startRaw)
	if err != nil {
		t.Fatalf("hunk start %q: %v", startRaw, err)
	}
	span := 1
	if spanRaw != "" {
		if span, err = strconv.Atoi(spanRaw); err != nil {
			t.Fatalf("hunk span %q: %v", spanRaw, err)
		}
	}
	return file + "\tNEW\t" + strconv.Itoa(start) + "\t" + strconv.Itoa(start+span-1)
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Errorf("write %s: %v", path, err)
	}
}

// git runs one hermetic git command in dir.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	// A descendant holding the captured pipe open must not hold the helper.
	cmd.WaitDelay = 10 * time.Second
	cmd.Dir = dir
	cmd.Env = testenv.Base(nil)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// flowRepo is a checkout with one committed file and one tracked change.
func flowRepo(t *testing.T) string {
	t.Helper()
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git(t, repo, "init", "-q")
	write(t, filepath.Join(repo, ".gitignore"), ".verdict/\n")
	write(t, filepath.Join(repo, "notes.txt"), "top\nold line\nbottom\n")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "base")
	write(t, filepath.Join(repo, "notes.txt"), "top\nnew line\nbottom\n")
	return repo
}

// flowRequest wires a loop through the shipped services: real fetch-local,
// run, record, gate, and verify, with only the agent played in-process.
func flowRequest(t *testing.T, repo string, agent *agentCommander) *Request {
	t.Helper()
	root := t.TempDir()
	home := t.TempDir()
	return &Request{
		Flow: &reviewflow.Flow{
			Runtime: &core.Runtime{
				Env: flowEnv(t, home), Now: flowNow, Progress: &testkit.Collector{},
			},
			Root:           &root,
			Effective:      core.Defaults(),
			Commander:      coreexec.Runner{OutputCap: coreexec.FetchOutputCap, MissingTool: true},
			AgentCommander: agent,
			LookPath: func(bin string) (string, error) {
				if bin == agentBinary {
					return "/fake/bin/" + bin, nil
				}
				return exec.LookPath(bin)
			},
			Environ: testenv.Base(nil),
		},
		RepoRoot:    repo,
		Repo:        "acme/app",
		Agent:       agentBinary,
		MaxRounds:   3,
		MaxSeverity: "informational",
		// The integration agent's verify command is the test's own; a CI
		// host without the platform sandbox would otherwise refuse it.
		VerifyNoSandbox: true,
		Timeout:         5 * time.Minute,
		Output:          filepath.Join(t.TempDir(), "receipts"),
	}
}

// sideBySide is flowRequest for a leg that runs beside others, so it cannot
// move the test process into repo, where the shipped loop's own process stands:
// both commanders start there instead. Serial, these legs sum past go test's
// package timeout on a busy machine.
func sideBySide(t *testing.T, repo string, agent *agentCommander) *Request {
	t.Helper()
	req := flowRequest(t, repo, agent)
	req.Flow.Commander = stationed{inner: req.Flow.Commander, dir: repo}
	agent.stands = repo
	return req
}

// TestLoopThroughTheShippedServices proves the production wiring end to end:
// round 1 reviews, records, fails the gate, fixes, and verifies; round 2
// re-fetches the fixed tree and passes. Both spawns of round 1 reach the
// month-to-date scan priced: the review from its prompt-shaped (undated,
// schema-2) cost.json, the fix from its fix-cost.json report — so a loop
// with --max-cost-usd proceeds past round 1 with the review counted.
// The agent attests coverage only because the bundle's procedure.md asks for
// it, so the pass also proves the handoff asks for what the default gate
// requires.
//
// fetch-local reads the process working directory, so this leg chdirs, proving
// the shipped posture, and cannot run in parallel; the other legs stand their
// commanders in the repository instead ([sideBySide]).
func TestLoopThroughTheShippedServices(t *testing.T) {
	repo := flowRepo(t)
	t.Chdir(repo)
	agent := &agentCommander{t: t, reportFixCost: true, followsProcedure: true}
	req := flowRequest(t, repo, agent)
	req.MaxCostUSD = "5"
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("loop refused: %v", ref)
	}
	if resp.Data.Stop != StopPass || len(resp.Data.Rounds) != 2 {
		t.Fatalf("stop=%s rounds=%+v refusal=%+v, want a pass in round 2",
			resp.Data.Stop, resp.Data.Rounds, resp.Data.Refusal)
	}
	if got := strings.Join(agent.spawns, ","); got != "review,fix,review" {
		t.Errorf("spawns = %s, want review,fix,review", got)
	}
	assertOnlyTheFixInTheCheckout(t, repo, agent)
	assertFixedRound(t, &resp.Data.Rounds[0])
	mtd := spend.AggregateMTD(readcommon.StateDir(repo), flowNow())
	if mtd.KnownUSD != "0.5" || mtd.UnknownCount != 0 {
		t.Errorf("month-to-date = %+v, want 0.5 known (two reviews and the priced fix)", mtd)
	}
}

// assertOnlyTheFixInTheCheckout proves the confinement split: each review
// spawn starts in a disposable review snapshot, never the checkout, while the
// fix spawn — whose job is editing the working tree — starts in it.
func assertOnlyTheFixInTheCheckout(t *testing.T, repo string, agent *agentCommander) {
	t.Helper()
	for i, spawn := range agent.spawns {
		dir := agent.dirs[i]
		switch {
		case spawn == "fix" && dir != repo:
			t.Errorf("fix spawn %d ran in %q, want the checkout %q", i, dir, repo)
		case spawn == "review" && (dir == repo || !strings.Contains(dir, "verdict-snapshot-")):
			t.Errorf("review spawn %d ran in %q, want a review snapshot", i, dir)
		}
	}
}

// assertFixedRound proves round 1 failed its gate on the one finding, ran a
// verified fix, and priced both spawns.
func assertFixedRound(t *testing.T, rd *Round) {
	t.Helper()
	if rd.Open == nil || *rd.Open != 1 || rd.Gate == nil || *rd.Gate {
		t.Errorf("round 1 = open %v gate %v, want one open finding and a failed gate", rd.Open, rd.Gate)
	}
	assertVerifyExit(t, rd.Fix, 0)
	if rd.CostUSD == nil || *rd.CostUSD != 0.4 {
		t.Errorf("round 1 cost = %v, want the review's 0.1 plus the fix's reported 0.3", rd.CostUSD)
	}
}

// TestLoopUnreportedFixSpendStopsACostCeiling proves the fail-closed rule
// through the shipped scan: the fix agent reports nothing, so its ledger row
// counts as unknown spend, and a loop with --max-cost-usd stops before round
// 2's review instead of spending blind.
func TestLoopUnreportedFixSpendStopsACostCeiling(t *testing.T) {
	t.Parallel()
	repo := flowRepo(t)
	agent := &agentCommander{t: t}
	req := sideBySide(t, repo, agent)
	req.MaxCostUSD = "5"
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("loop refused: %v", ref)
	}
	if resp.Data.Stop != StopCostBudget || resp.Data.Refusal == nil || resp.Data.Refusal.Code != codeBudgetUnknown {
		t.Fatalf("stop=%s refusal=%+v, want cost-budget carrying budget-unknown", resp.Data.Stop, resp.Data.Refusal)
	}
	if got := strings.Join(agent.spawns, ","); got != "review,fix" {
		t.Errorf("spawns = %s, want review,fix and nothing after the unmeasured fix", got)
	}
	mtd := spend.AggregateMTD(readcommon.StateDir(repo), flowNow())
	if mtd.UnknownCount != 1 || mtd.KnownUSD != "0.1" {
		t.Errorf("month-to-date = %+v, want the review's 0.1 known and the fix spawn unknown", mtd)
	}
}

// flowLoop runs one integration loop to completion.
func flowLoop(t *testing.T, agent *agentCommander, maxCost string) (*Response, string) {
	t.Helper()
	repo := flowRepo(t)
	req := sideBySide(t, repo, agent)
	req.MaxCostUSD = maxCost
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("loop refused: %v", ref)
	}
	return resp, repo
}

// TestLoopRepairsAReviewThatOmitsCoverage proves the loop's review repairs
// what its own record step would refuse: the first attempt carries no
// coverage[], run sends it back with the coverage gap, and the round reaches
// record and gate instead of stopping refused coverage-incomplete. Every
// review spawn carries claude's scoped bundle grant and no edit grant, the fix
// spawn carries the edit grant, and the operator's `--` tail reaches all.
func TestLoopRepairsAReviewThatOmitsCoverage(t *testing.T) {
	t.Parallel()
	agent := &agentCommander{t: t, coverageLate: true, reportFixCost: true}
	repo := flowRepo(t)
	req := sideBySide(t, repo, agent)
	req.AgentArgs = []string{"--model", "opus"}
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("loop refused: %v", ref)
	}
	if resp.Data.Stop != StopPass || len(resp.Data.Rounds) != 2 {
		t.Fatalf("stop=%s refusal=%+v, want a pass in round 2", resp.Data.Stop, resp.Data.Refusal)
	}
	if rd := resp.Data.Rounds[0]; rd.Open == nil || *rd.Open != 1 || rd.Gate == nil || *rd.Gate {
		t.Errorf("round 1 = open %v gate %v, want record and a failed gate after the repair", rd.Open, rd.Gate)
	}
	if got := strings.Join(agent.spawns, ","); got != "review,review,fix,review" {
		t.Errorf("spawns = %s, want the repaired review, the fix, and the re-review", got)
	}
	// The operator's `--` tail reaches every spawn, and the edit grant the
	// fix alone: the review of untrusted content is never armed to edit.
	assertSpawnGrants(t, agent)
	assertEverySpawnCarries(t, agent, "opus")
}

// assertEverySpawnCarries proves an operator argument reached every spawn.
func assertEverySpawnCarries(t *testing.T, agent *agentCommander, arg string) {
	t.Helper()
	for i, argv := range agent.argvs {
		if !slices.Contains(argv, arg) {
			t.Errorf("%s argv = %q lacks the operator's %q", agent.spawns[i], argv[:len(argv)-1], arg)
		}
	}
}

// assertSpawnGrants proves the edit grant rides the fix spawn alone, the
// scoped bundle grant every review spawn alone, and every spawn keeps the
// shell denial.
func assertSpawnGrants(t *testing.T, agent *agentCommander) {
	t.Helper()
	for i, argv := range agent.argvs {
		// The edit grant is acceptEdits; a review pins the default mode.
		edits := slices.Contains(argv, "acceptEdits")
		grant := slices.ContainsFunc(argv, func(a string) bool { return strings.HasPrefix(a, "--allowedTools=Edit(") })
		if fix := agent.spawns[i] == "fix"; edits != fix || grant == fix || !slices.Contains(argv, shellDenial) {
			t.Errorf("%s argv = %q, want the edit grant only on the fix, the bundle grant only on reviews, "+
				"and the shell denial on every spawn", agent.spawns[i], argv[:len(argv)-1])
		}
	}
}

// shellDenial is claude's restriction every loop spawn carries.
const shellDenial = "--disallowedTools=Bash,PowerShell"

// TestLoopPassesAtImportantWithAnInformationalFinding proves --max-severity
// reaches the gate: an informational finding stays open and shown, and the
// default tier passes the round instead of spending a fix on it.
func TestLoopPassesAtImportantWithAnInformationalFinding(t *testing.T) {
	t.Parallel()
	repo := flowRepo(t)
	agent := &agentCommander{t: t, severity: "informational"}
	req := sideBySide(t, repo, agent)
	req.MaxSeverity = "important"
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("loop refused: %v", ref)
	}
	rd := resp.Data.Rounds
	if resp.Data.Stop != StopPass || len(rd) != 1 || rd[0].Open == nil || *rd[0].Open != 1 {
		t.Fatalf("stop=%s refusal=%+v rounds=%+v, want a pass in round 1 with the informational finding open", resp.Data.Stop, resp.Data.Refusal, rd)
	}
	if got := strings.Join(agent.spawns, ","); got != "review" {
		t.Errorf("spawns = %s, want the review alone", got)
	}
}

// TestLoopPassesACleanTree proves a tree with nothing to fix passes in round
// 1 without a fix spawn: the agent attests the empty change as the procedure
// asks, so the default gate grades coverage as nothing to measure.
func TestLoopPassesACleanTree(t *testing.T) {
	t.Parallel()
	repo := flowRepo(t)
	git(t, repo, "checkout", "--", "notes.txt")
	agent := &agentCommander{t: t, followsProcedure: true}
	resp, ref := Run(t.Context(), sideBySide(t, repo, agent))
	if ref != nil {
		t.Fatalf("loop refused: %v", ref)
	}
	if resp.Data.Stop != StopPass || len(resp.Data.Rounds) != 1 {
		t.Fatalf("stop=%s rounds=%d refusal=%+v, want a pass in round 1",
			resp.Data.Stop, len(resp.Data.Rounds), resp.Data.Refusal)
	}
	if got := strings.Join(agent.spawns, ","); got != "review" {
		t.Errorf("spawns = %s, want the one review and no fix", got)
	}
}

// TestLoopDatedCostIsNotCountedTwice proves the legacy dated cost record,
// which the month-to-date scan counts itself, prices the review's receipt at
// zero beside it instead of adding the amount twice.
func TestLoopDatedCostIsNotCountedTwice(t *testing.T) {
	t.Parallel()
	resp, repo := flowLoop(t, &agentCommander{t: t, reportFixCost: true, datedCost: true}, "5")
	if resp.Data.Stop != StopPass {
		t.Fatalf("stop=%s refusal=%+v, want a pass", resp.Data.Stop, resp.Data.Refusal)
	}
	mtd := spend.AggregateMTD(readcommon.StateDir(repo), flowNow())
	if mtd.KnownUSD != "0.5" || mtd.UnknownCount != 0 {
		t.Errorf("month-to-date = %+v, want 0.5 known: each review once and the fix", mtd)
	}
}

// TestLoopFixThatNeverStartedIsFree proves a fix whose process never started
// is priced at zero rather than left as unknown spend forever.
func TestLoopFixThatNeverStartedIsFree(t *testing.T) {
	t.Parallel()
	resp, repo := flowLoop(t, &agentCommander{t: t, fixNeverStarts: true}, "")
	if resp.Data.Stop != StopRefused || resp.Data.Refusal == nil || resp.Data.Refusal.Code != "agent-spawn-failed" {
		t.Fatalf("stop=%s refusal=%+v, want refused carrying agent-spawn-failed", resp.Data.Stop, resp.Data.Refusal)
	}
	mtd := spend.AggregateMTD(readcommon.StateDir(repo), flowNow())
	if mtd.KnownUSD != "0.1" || mtd.UnknownCount != 0 {
		t.Errorf("month-to-date = %+v, want the review's 0.1 and the unstarted fix free", mtd)
	}
}

// TestLoopFailedFixKeepsItsReportedSpend proves a fix that exits non-zero
// after reporting its spend is still priced: it ran, so it spent.
func TestLoopFailedFixKeepsItsReportedSpend(t *testing.T) {
	t.Parallel()
	resp, repo := flowLoop(t, &agentCommander{t: t, reportFixCost: true, fixExit: 3}, "")
	if resp.Data.Stop != StopAgentFailed {
		t.Fatalf("stop=%s refusal=%+v, want agent-failed", resp.Data.Stop, resp.Data.Refusal)
	}
	mtd := spend.AggregateMTD(readcommon.StateDir(repo), flowNow())
	if mtd.KnownUSD != "0.4" || mtd.UnknownCount != 0 {
		t.Errorf("month-to-date = %+v, want the review's 0.1 plus the failed fix's reported 0.3", mtd)
	}
}

// TestLoopPricesEachReviewAttemptFromItsOwnRecord proves a repaired review
// counts both attempts: each is a fresh process that rewrites cost.json for
// its own run, so the first attempt's record is captured before the repair
// overwrites it. Two $0.1 attempts, the $0.3 fix, and round 2's $0.1 review
// make $0.6.
func TestLoopPricesEachReviewAttemptFromItsOwnRecord(t *testing.T) {
	t.Parallel()
	agent := &agentCommander{t: t, reportFixCost: true, repairFirst: true}
	resp, repo := flowLoop(t, agent, "5")
	if resp.Data.Stop != StopPass {
		t.Fatalf("stop=%s refusal=%+v, want a pass", resp.Data.Stop, resp.Data.Refusal)
	}
	if got := strings.Join(agent.spawns, ","); got != "review,review,fix,review" {
		t.Fatalf("spawns = %s, want a repaired round-1 review", got)
	}
	mtd := spend.AggregateMTD(readcommon.StateDir(repo), flowNow())
	if mtd.KnownUSD != "0.6" || mtd.UnknownCount != 0 {
		t.Errorf("month-to-date = %+v, want 0.6 known: both review attempts, the fix, and round 2", mtd)
	}
}

// TestLoopAttemptWithoutItsOwnRecordStaysUnknown proves a repair attempt that
// wrote no cost record is unknown, never priced from the earlier attempt's
// file and never free, so a cost-ceilinged loop stops on it.
func TestLoopAttemptWithoutItsOwnRecordStaysUnknown(t *testing.T) {
	t.Parallel()
	agent := &agentCommander{t: t, reportFixCost: true, repairFirst: true, repairNoCost: true}
	resp, repo := flowLoop(t, agent, "5")
	if resp.Data.Stop != StopCostBudget || resp.Data.Refusal == nil || resp.Data.Refusal.Code != codeBudgetUnknown {
		t.Fatalf("stop=%s refusal=%+v, want budget-unknown", resp.Data.Stop, resp.Data.Refusal)
	}
	mtd := spend.AggregateMTD(readcommon.StateDir(repo), flowNow())
	if mtd.KnownUSD != "0.1" || mtd.UnknownCount != 1 {
		t.Errorf("month-to-date = %+v, want attempt 1's 0.1 known and attempt 2 unknown", mtd)
	}
}

// TestLoopUncountedDatedCostIsPriced proves a record whose `at` the monthly
// scan cannot count (here malformed) prices the review from its est_usd
// instead of vanishing from every total.
func TestLoopUncountedDatedCostIsPriced(t *testing.T) {
	t.Parallel()
	agent := &agentCommander{t: t, reportFixCost: true, datedCost: true, costAt: "yesterday"}
	resp, repo := flowLoop(t, agent, "5")
	if resp.Data.Stop != StopPass {
		t.Fatalf("stop=%s refusal=%+v, want a pass", resp.Data.Stop, resp.Data.Refusal)
	}
	mtd := spend.AggregateMTD(readcommon.StateDir(repo), flowNow())
	if mtd.KnownUSD != "0.5" || mtd.UnknownCount != 0 {
		t.Errorf("month-to-date = %+v, want 0.5 known: two reviews and the fix", mtd)
	}
}

// TestLoopMeasuresSpendFromTheCLIsOwnOutput proves the measured source: the
// agent writes no cost record and no fix-cost.json, yet every spawn is priced
// from the json result the CLI prints — requested on every loop spawn — so a
// cost-ceilinged loop proceeds past round 1 and the monthly scan counts it.
func TestLoopMeasuresSpendFromTheCLIsOwnOutput(t *testing.T) {
	t.Parallel()
	agent := &agentCommander{t: t, measured: true}
	resp, repo := flowLoop(t, agent, "5")
	if resp.Data.Stop != StopPass || len(resp.Data.Rounds) != 2 {
		t.Fatalf("stop=%s refusal=%+v, want a pass in round 2", resp.Data.Stop, resp.Data.Refusal)
	}
	for _, argv := range agent.argvs {
		if !slices.Equal(argv[1:4], []string{"-p", "--output-format", "json"}) {
			t.Errorf("argv = %q, want the json output requested", argv)
		}
	}
	mtd := spend.AggregateMTD(readcommon.StateDir(repo), flowNow())
	if mtd.KnownUSD != "0.5" || mtd.UnknownCount != 0 {
		t.Errorf("month-to-date = %+v, want 0.5 measured: two reviews and the fix", mtd)
	}
	assertPricedBy(t, repo, spend.PricedMeasured)
}

// assertPricedBy proves every spawn receipt in the repository names source.
func assertPricedBy(t *testing.T, repo, source string) {
	t.Helper()
	ledgers, err := filepath.Glob(filepath.Join(readcommon.StateDir(repo), "*", "budget.json"))
	if err != nil || len(ledgers) == 0 {
		t.Fatalf("no spawn ledgers (err %v)", err)
	}
	for _, path := range ledgers {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(raw), `"priced_by": "`+source+`"`) != strings.Count(string(raw), `"scope": "spawn"`) {
			t.Errorf("%s = %s, want every spawn priced_by %s", path, raw, source)
		}
	}
}

// TestLoopProjectsAnUnreportedSpawnFromPastMeasuredRuns proves the projected
// source: the fix reports nothing and prints no cost, so it is priced at the
// median of past measured spawns of the same agent — the loop proceeds under
// its cost ceiling with the receipt labeled projected.
func TestLoopProjectsAnUnreportedSpawnFromPastMeasuredRuns(t *testing.T) {
	t.Parallel()
	repo := flowRepo(t)
	past := filepath.Join(readcommon.StateDir(repo), "local-loop-earlier-1")
	if err := os.MkdirAll(past, 0o755); err != nil {
		t.Fatal(err)
	}
	ledger := `[{"at":"2026-05-01T09:00:00Z","execution_id":"a","scope":"spawn","agent":"claude","model":"",` +
		`"projected_usd":0.2,"priced_by":"measured"},` +
		`{"at":"2026-05-01T09:05:00Z","execution_id":"b","scope":"spawn","agent":"claude","model":"",` +
		`"projected_usd":0.4,"priced_by":"tokens"},` +
		`{"at":"2026-05-01T09:10:00Z","execution_id":"c","scope":"spawn","agent":"codex","model":"",` +
		`"projected_usd":9,"priced_by":"measured"}]`
	if err := os.WriteFile(filepath.Join(past, "budget.json"), []byte(ledger), 0o600); err != nil {
		t.Fatal(err)
	}
	agent := &agentCommander{t: t}
	req := sideBySide(t, repo, agent)
	req.MaxCostUSD = "5"
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("loop refused: %v", ref)
	}
	if resp.Data.Stop != StopPass {
		t.Fatalf("stop=%s refusal=%+v, want a pass on the projected fix", resp.Data.Stop, resp.Data.Refusal)
	}
	raw, err := os.ReadFile(filepath.Join(readcommon.StateDir(repo), resp.Data.Rounds[0].Bundle, "budget.json"))
	if err != nil || !strings.Contains(string(raw), `"projected_usd": 0.3,`) ||
		!strings.Contains(string(raw), `"priced_by": "projected"`) {
		t.Errorf("round 1 ledger = %s (err %v), want the fix projected at the claude median 0.3", raw, err)
	}
}

// TestLoopMalformedOutputFallsToTheSelfReport proves a capture that does not
// match the CLI's documented shape measures nothing: the spawns fall to the
// next source, the agent's own cost record and fix-cost.json.
func TestLoopMalformedOutputFallsToTheSelfReport(t *testing.T) {
	t.Parallel()
	agent := &agentCommander{t: t, brokenOutput: true, reportFixCost: true}
	resp, repo := flowLoop(t, agent, "5")
	if resp.Data.Stop != StopPass {
		t.Fatalf("stop=%s refusal=%+v, want a pass", resp.Data.Stop, resp.Data.Refusal)
	}
	mtd := spend.AggregateMTD(readcommon.StateDir(repo), flowNow())
	if mtd.KnownUSD != "0.5" || mtd.UnknownCount != 0 {
		t.Errorf("month-to-date = %+v, want 0.5 from the self-reports", mtd)
	}
	assertPricedBy(t, repo, spend.PricedAgent)
}

// TestLoopMeasuredOutranksTheSelfReport proves the priority order: a spawn
// with both the CLI's own cost and the agent's self-report is priced from the
// measurement.
//
// The self-report is the dated record the month-to-date scan would count on
// its own: beside the measured receipts it counts nowhere, so the round costs
// exactly what the CLIs measured.
func TestLoopMeasuredOutranksTheSelfReport(t *testing.T) {
	t.Parallel()
	agent := &agentCommander{t: t, measured: true, selfReportToo: true, reportFixCost: true, datedCost: true}
	resp, repo := flowLoop(t, agent, "5")
	if resp.Data.Stop != StopPass {
		t.Fatalf("stop=%s refusal=%+v, want a pass", resp.Data.Stop, resp.Data.Refusal)
	}
	assertPricedBy(t, repo, spend.PricedMeasured)
	mtd := spend.AggregateMTD(readcommon.StateDir(repo), flowNow())
	if mtd.KnownUSD != "0.5" || mtd.UnknownCount != 0 {
		t.Errorf("month-to-date = %+v, want only the measured 0.5", mtd)
	}
}

// TestLoopCappedFixIsNotFree proves a fix process that ran and then failed —
// here on the capture cap — spent: its receipt is unknown, never priced zero
// as a launch that never started.
func TestLoopCappedFixIsNotFree(t *testing.T) {
	t.Parallel()
	resp, repo := flowLoop(t, &agentCommander{t: t, fixCapped: true}, "")
	if resp.Data.Refusal == nil {
		t.Fatalf("stop=%s, want the capped fix's refusal", resp.Data.Stop)
	}
	mtd := spend.AggregateMTD(readcommon.StateDir(repo), flowNow())
	if mtd.UnknownCount != 1 {
		t.Errorf("month-to-date = %+v, want the capped fix unknown", mtd)
	}
}

// TestLoopRetriesAnAgentThatRejectsTheUsageFlag proves an agent CLI too old
// for the structured-output flag never fails the loop: the first spawn is
// retried without it, and the loop stops asking for it.
func TestLoopRetriesAnAgentThatRejectsTheUsageFlag(t *testing.T) {
	t.Parallel()
	agent := &agentCommander{t: t, rejectUsage: true, reportFixCost: true}
	resp, _ := flowLoop(t, agent, "")
	if resp.Data.Stop != StopPass {
		t.Fatalf("stop=%s refusal=%+v, want a pass", resp.Data.Stop, resp.Data.Refusal)
	}
	flagged := 0
	for _, argv := range agent.argvs {
		if slices.Contains(argv, "--output-format") {
			flagged++
		}
	}
	if flagged != 1 {
		t.Errorf("%d spawns carried the rejected flag, want only the first: %q", flagged, agent.argvs)
	}
}

// TestLoopFixRefusesALinkedPatchFile proves the fix spawn never starts over a
// symlinked patch.json or fix-cost.json in the round bundle: verdict reads
// both back, and a link would point that read, and the agent's write, at the
// file it names.
func TestLoopFixRefusesALinkedPatchFile(t *testing.T) {
	t.Parallel()
	assertFixRefusesPlanted(t, func(dir string) error {
		return os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), filepath.Join(dir, patchFile))
	})
}

// assertFixRefusesPlanted plants one entry in a fresh round bundle, then
// proves the fix phase refuses artifact-path-unsafe without spawning.
func assertFixRefusesPlanted(t *testing.T, plant func(dir string) error) {
	t.Helper()
	dir := t.TempDir()
	if err := plant(dir); err != nil {
		t.Fatalf("plant: %v", err)
	}
	agent := &agentCommander{t: t}
	repo := t.TempDir()
	p := &flowPhases{req: flowRequest(t, repo, agent)}
	b := &reviewflow.Bundle{Dir: repo, Repo: "acme/app", Pr: "local-x"}
	ref := p.fix(t.Context(), b, reviewflow.Launch{Agent: agentBinary, TimeoutRaw: "60"}, "fix", dir, "id")
	if ref == nil || ref.Code != "artifact-path-unsafe" {
		t.Fatalf("ref = %v, want artifact-path-unsafe", ref)
	}
	if len(agent.spawns) != 0 {
		t.Errorf("spawns = %q, want none", agent.spawns)
	}
}

// TestLoopVerifyReceivesTheDefaultSandbox records the posture the verify
// service itself receives under the default — no opt-out set — so a
// regression in the default cannot hide behind the plan's rendering.
func TestLoopVerifyReceivesTheDefaultSandbox(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	req := flowRequest(t, repo, &agentCommander{t: t})
	req.VerifyNoSandbox = false
	var got *verifycore.Request
	p := &flowPhases{req: req, runVerify: func(_ context.Context, r *verifycore.Request) (*verifycore.Response, *core.RefusalError) {
		got = r
		return &verifycore.Response{}, nil
	}}
	p.verify(t.Context(), &reviewflow.Bundle{Dir: repo, Repo: "acme/app", Pr: "local-x"}, "60")
	if got == nil || !got.Sandbox || got.SandboxNetworkOnly {
		t.Fatalf("verify request = %+v, want the full sandbox by default", got)
	}
}

// TestLoopFixRefusesAHardLinkedPatchFile proves the fix phase applies the
// review walk's hard-link check to patch.json, on every platform that can
// make the link: a patch.json hard-linked to a file outside the bundle would
// carry verdict's read, and the agent's write, to that file.
func TestLoopFixRefusesAHardLinkedPatchFile(t *testing.T) {
	t.Parallel()
	assertFixRefusesPlanted(t, func(dir string) error {
		source := filepath.Join(t.TempDir(), "main.go")
		if err := os.WriteFile(source, []byte("package main\n"), 0o600); err != nil {
			return err
		}
		if err := os.Link(source, filepath.Join(dir, patchFile)); err != nil {
			t.Skipf("hard links unavailable on this filesystem: %v", err)
		}
		return nil
	})
}

// SimulatesProcesses marks a test double: it starts no host process,
// so no review launch through it is OS-sandboxed.
func (*agentCommander) SimulatesProcesses() bool { return true }

// flowEnv is the injected environment of an integration loop: its HOME, and
// a temp directory of its own — TMPDIR, and TMP and TEMP as Windows reads
// them — so the review snapshots of the fixture checkout, itself in the
// host temp directory, are kept apart from it.
func flowEnv(t *testing.T, home string) map[string]string {
	t.Helper()
	tmp := t.TempDir()
	return map[string]string{"HOME": home, "TMPDIR": tmp, "TMP": tmp, "TEMP": tmp}
}
