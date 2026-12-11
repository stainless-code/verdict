package backtest

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/testenv"
)

const replayTestRun = "ra"

type replayFixture struct {
	look func(string) (string, error)
	repo *repo
	rec  *recorder
	log  string
	mine MineDoc
	env  []string
}

func newReplayFixture(t *testing.T) *replayFixture {
	t.Helper()
	tpl := replayTemplateFor(t)
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(tpl.dir)); err != nil {
		t.Fatalf("copy the mined fixture: %v", err)
	}
	var doc MineDoc
	if err := json.Unmarshal(tpl.mine, &doc); err != nil {
		t.Fatalf("decode the mined fixture: %v", err)
	}
	f := &replayFixture{repo: &repo{t: t, dir: dir, day: tpl.day}, mine: doc, rec: &recorder{}}
	f.log = filepath.Join(t.TempDir(), "agent.log")
	f.setEnv("HOME", t.TempDir())
	f.setEnv("XDG_CONFIG_HOME", t.TempDir())
	return f
}

func (f *replayFixture) setEnv(key, value string) {
	f.env = f.environ()
	prefix := key + "="
	f.env = slices.DeleteFunc(slices.Clone(f.env), func(kv string) bool { return strings.HasPrefix(kv, prefix) })
	f.env = append(f.env, prefix+value)
}

func (f *replayFixture) lookPath(name string) (string, error) {
	if f.look != nil {
		return f.look(name)
	}
	return exec.LookPath(name)
}

func (f *replayFixture) runner() core.Commander {
	return plantedRunner{inner: coreexec.Runner{OutputCap: coreexec.FetchOutputCap, MissingTool: true}, fixture: f}
}

type plantedRunner struct {
	inner   core.Commander
	fixture *replayFixture
}

type toolGate interface {
	LookPath(tool string) error
}

func (p plantedRunner) LookPath(tool string) error {
	if gate, ok := p.inner.(toolGate); ok {
		return gate.LookPath(tool)
	}
	return nil
}

func (p plantedRunner) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if p.fixture.look != nil && len(cmd.Argv) > 0 && !strings.ContainsRune(cmd.Argv[0], filepath.Separator) {
		if bin, err := p.fixture.look(cmd.Argv[0]); err == nil {
			pinned := *cmd
			pinned.Argv = append([]string{bin}, cmd.Argv[1:]...)
			cmd = &pinned
		}
	}
	return p.inner.Run(ctx, cmd)
}

func (f *replayFixture) environ() []string {
	if f.env == nil {
		return testenv.WithoutAgentEnv(os.Environ())
	}
	return f.env
}

type replayTemplate struct {
	dir  string
	mine []byte
	day  int
}

var (
	replayTemplateMu    sync.Mutex
	replayTemplateBase  *replayTemplate
	replayTemplateTries int
	replayTemplateRoot  string
)

func replayTemplateFor(t *testing.T) *replayTemplate {
	t.Helper()
	replayTemplateMu.Lock()
	defer replayTemplateMu.Unlock()
	if replayTemplateBase != nil {
		return replayTemplateBase
	}
	replayTemplateTries++
	dir := filepath.Join(replayTemplateRoot, "mined-"+strconv.Itoa(replayTemplateTries))
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r, base := buildTwoCandidateRepo(newRepoAt(t, dir))
	mined := runMine(t, r, base).Mine
	doc := MineDoc{SchemaVersion: schemaVersion, Method: methodSZZ, Candidates: mined.Candidates, Skipped: mined.Skipped}
	(&replayFixture{repo: r}).writeMine(t, replayTestRun, &doc)
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	replayTemplateBase = &replayTemplate{dir: dir, mine: raw, day: r.day}
	return replayTemplateBase
}

func (f *replayFixture) request(t *testing.T, mutate func(*ReplayRequest)) *ReplayRequest {
	t.Helper()
	req := &ReplayRequest{
		Runtime: &core.Runtime{
			Commander: f.runner(),
			Env:       userEnv(t, nil),
			Progress:  f.rec,
			Now:       func() time.Time { return time.Date(2024, 2, 1, 12, 0, 0, 0, time.UTC) },
		},
		LookPath:  f.lookPath,
		Effective: core.Defaults(),
		Environ:   f.environ(),
		RepoRoot:  f.repo.dir,
		Run:       replayTestRun,
		Agent:     "claude",
	}
	if mutate != nil {
		mutate(req)
	}
	return req
}

func (f *replayFixture) writeMine(t *testing.T, run string, doc *MineDoc) {
	t.Helper()
	dir := filepath.Join(f.repo.dir, ".verdict", "backtest", run)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "mine.json"), jq.Pretty(doc))
}

func runReplayRefusal(t *testing.T, req *ReplayRequest) *core.RefusalError {
	t.Helper()
	resp, ref := RunReplay(t.Context(), req)
	if ref == nil {
		t.Fatalf("no refusal; data %+v", resp.Data)
	}
	return ref
}

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(testenv.MaybeFindingsReview(path, body)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReplayRefusesBadInputs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		mutate func(*ReplayRequest)
		code   string
		part   string
	}{
		{name: "missing mine", mutate: func(r *ReplayRequest) { r.Run = "absent" }, code: "missing-bundle", part: "no mine.json"},
		{name: "empty run", mutate: func(r *ReplayRequest) { r.Run = "" }, code: "bad-flags", part: "--run <id>"},
		{name: "path run", mutate: func(r *ReplayRequest) { r.Run = "../ra" }, code: "bad-slug", part: "lowercase letters"},
		{name: "overlong run", mutate: func(r *ReplayRequest) { r.Run = strings.Repeat("a", 43) }, code: "bad-slug", part: "at most 42 bytes"},
		{name: "zero budget", mutate: func(r *ReplayRequest) { r.BudgetRaw = "0" }, code: "bad-flags", part: "--budget-usd"},
		{name: "word budget", mutate: func(r *ReplayRequest) { r.BudgetRaw = "five" }, code: "bad-flags", part: "--budget-usd"},
		{name: "zero reviews", mutate: func(r *ReplayRequest) { r.MaxReviewsRaw = "0" }, code: "bad-flags", part: "--max-reviews"},
		{name: "too many reviews", mutate: func(r *ReplayRequest) { r.MaxReviewsRaw = "100" }, code: "bad-flags", part: "at most 99"},
		{name: "zero timeout", mutate: func(r *ReplayRequest) { r.TimeoutRaw = "0" }, code: "bad-timeout", part: "timeout"},
		{name: "zero rounds", mutate: func(r *ReplayRequest) { r.RoundsRaw = "0" }, code: "bad-flags", part: "--rounds must be 1-5"},
		{name: "six rounds", mutate: func(r *ReplayRequest) { r.RoundsRaw = "6" }, code: "bad-flags", part: "--rounds must be 1-5"},
		{name: "word rounds", mutate: func(r *ReplayRequest) { r.RoundsRaw = "two" }, code: "bad-flags", part: "--rounds must be 1-5"},
		{name: "unknown agent", mutate: func(r *ReplayRequest) { r.Agent = "nope" }, code: "unknown-agent", part: "known: claude, codex"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { checkBadInput(t, tc.mutate, tc.code, tc.part) })
	}
}

func TestRunIDCapFillsTheBundleNameCap(t *testing.T) {
	t.Parallel()
	if got := strconv.Itoa(replayMaxReviews); got != "99" {
		t.Fatalf("replayMaxReviews = %s; the frame budgets for a two-digit index", got)
	}
	longest := strings.Repeat("a", runIDMax)
	if got := len(longest); got != 42 {
		t.Fatalf("runIDMax = %d; want 42 bytes", got)
	}
	name := replayBundleName(longest, replayMaxReviews)
	if want := "bt-99-" + longest; name != want {
		t.Errorf("widest bundle name = %q, want %q", name, want)
	}
	if got := len(name); got != 48 {
		t.Errorf("widest bundle name = %d bytes; the store's cap is 48, so one more byte truncates", got)
	}
}

func TestReplayRefusesAnUncreatableStateDir(t *testing.T) {
	t.Parallel()
	f := newReplayFixture(t)
	state := filepath.Join(f.repo.dir, ".verdict", "state")
	writeTestFile(t, state, "not a directory")
	ref := runReplayRefusal(t, f.request(t, nil))
	if ref.Code != codeBacktestFail || !strings.Contains(ref.Message, "cannot create") {
		t.Fatalf("refusal = %s: %s; want %s naming the directory it cannot create", ref.Code, ref.Message, codeBacktestFail)
	}
	if _, err := os.Stat(filepath.Join(f.repo.dir, ".verdict", "backtest", replayTestRun, "prs")); !os.IsNotExist(err) {
		t.Errorf("a refused run wrote resume records: %v", err)
	}
}

func checkBadInput(t *testing.T, mutate func(*ReplayRequest), code, part string) {
	t.Helper()
	f := newReplayFixture(t)
	ref := runReplayRefusal(t, f.request(t, mutate))
	if ref.Code != code {
		t.Fatalf("code = %q, want %q (%s)", ref.Code, code, ref.Message)
	}
	if !strings.Contains(ref.Message, part) {
		t.Errorf("message %q does not mention %q", ref.Message, part)
	}
	checkNothingBuilt(t, f)
}

func checkNothingBuilt(t *testing.T, f *replayFixture) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.repo.dir, ".verdict", "state"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "local-bt-") {
			t.Errorf("a refused run built bundle %s", entry.Name())
		}
	}
	if _, err := os.Stat(filepath.Join(f.repo.dir, ".verdict", "backtest", replayTestRun, "prs")); !os.IsNotExist(err) {
		t.Errorf("a refused run wrote resume records: %v", err)
	}
}

func (plantedRunner) SimulatesProcesses() bool { return true }
