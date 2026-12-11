package backtest

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	runcore "github.com/stainless-code/verdict/internal/core/run"
	"github.com/stainless-code/verdict/internal/egress"
	"github.com/stainless-code/verdict/internal/testenv"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == egress.RelayFlag {
		os.Exit(egress.Relay(os.Args[2:], os.Stderr))
	}
	if mode := os.Getenv(fakeAgentEnv); mode != "" {
		os.Exit(fakeAgentMain(mode))
	}
	root, err := os.MkdirTemp("", "verdict-backtest-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	replayTemplateRoot = root
	runcore.OthersWrite = testenv.PastSystemTemp(runcore.OthersWrite)
	code := testenv.Main(m)
	_ = os.RemoveAll(root)
	os.Exit(code)
}

type repo struct {
	t   *testing.T
	dir string
	day int
}

func newRepo(t *testing.T) *repo {
	t.Helper()
	return newRepoAt(t, t.TempDir())
}

func newRepoAt(t *testing.T, dir string) *repo {
	t.Helper()
	r := &repo{t: t, dir: dir, day: 1}
	r.git("init", "-q", "-b", "main")
	return r
}

func (r *repo) date() string {
	return time.Date(2024, 1, r.day, 0, 0, 0, 0, time.UTC).Format(gitDateLayout)
}

func (r *repo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.CommandContext(r.t.Context(), "git", args...)
	cmd.Dir = r.dir
	cmd.Env = testenv.Base(map[string]string{
		"GIT_AUTHOR_DATE":    r.date(),
		"GIT_COMMITTER_DATE": r.date(),
		"GIT_CONFIG_SYSTEM":  os.DevNull,
	})
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func (r *repo) write(name, body string) {
	r.t.Helper()
	path := filepath.Join(r.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repo) commit(msg string) string {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-qm", msg)
	r.day++
	return r.head()
}

func (r *repo) merge(branch, msg string) string {
	r.t.Helper()
	r.git("merge", "--no-ff", branch, "-m", msg)
	r.day++
	return r.head()
}

func (r *repo) squash(branch, msg string) string {
	r.t.Helper()
	r.git("merge", "--squash", branch)
	r.git("commit", "-qm", msg)
	r.day++
	return r.head()
}

func (r *repo) switchNew(branch string) {
	r.t.Helper()
	r.git("switch", "-qc", branch)
}

func (r *repo) switchMain() {
	r.t.Helper()
	r.git("switch", "-q", "main")
}

func (r *repo) gitAllow(args ...string) bool {
	r.t.Helper()
	cmd := exec.CommandContext(r.t.Context(), "git", args...)
	cmd.Dir = r.dir
	cmd.Env = testenv.Base(map[string]string{
		"GIT_AUTHOR_DATE":    r.date(),
		"GIT_COMMITTER_DATE": r.date(),
		"GIT_CONFIG_SYSTEM":  os.DevNull,
	})
	_, err := cmd.CombinedOutput()
	return err == nil
}

func (r *repo) head() string {
	r.t.Helper()
	return stringTrim(r.git("rev-parse", "HEAD"))
}

func stringTrim(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}

func writeGitConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func userEnv(t *testing.T, override map[string]string) map[string]string {
	t.Helper()
	tmp := t.TempDir()
	env := map[string]string{
		"GIT_CONFIG_SYSTEM": os.DevNull,
		"GIT_CONFIG_GLOBAL": writeGitConfig(t, ""),
		"TMPDIR":            tmp, "TMP": tmp, "TEMP": tmp,
	}
	maps.Copy(env, override)
	return env
}

func runMine(t *testing.T, r *repo, since string) *Data {
	t.Helper()
	resp, ref := Run(t.Context(), &Request{
		Runtime:  &core.Runtime{Commander: coreexec.Runner{MissingTool: true}, Env: userEnv(t, nil)},
		RepoRoot: r.dir, Mode: modeMine, Since: since, Until: "HEAD",
	})
	if ref != nil {
		t.Fatalf("refusal %s: %s", ref.Code, ref.Message)
	}
	return resp.Data
}
