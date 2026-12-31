package fetchcore

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/testkit"
)

// checkout is a folder of a repository to fetch from. The big tests run beside
// each other, so none of them may make its folder that of the process.
type checkout struct{ dir string }

// newCheckout also names the app.txt that most tests edit.
func newCheckout(t *testing.T) (in checkout, app string) {
	t.Helper()
	in = checkout{dir: testkit.Folder(t)}
	in.steps(t, []string{"init", "-q", "-b", "main"}, []string{"config", "user.email", "t@example.com"}, []string{"config", "user.name", "t"})
	return in, "app.txt"
}

func (in checkout) at(name string) string { return filepath.Join(in.dir, filepath.FromSlash(name)) }

func (in checkout) bundle() string { return in.at(".verdict/state/local-mine") }

func (in checkout) git(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir, cmd.WaitDelay = in.dir, 10*time.Second
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (in checkout) steps(t *testing.T, steps ...[]string) {
	t.Helper()
	for _, args := range steps {
		if out, err := in.git(t, args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func (in checkout) write(t *testing.T, name, body string) {
	t.Helper()
	mustWrite(t, in.at(name), body)
}

func (in checkout) fetchLocal(t *testing.T, flags *LocalFlags) (string, error) {
	t.Helper()
	var human, diag bytes.Buffer
	var streamed []string
	req := worktreeReq(nil, &human, &diag, &streamed)
	req.Commander, req.RepoRoot, req.Flags = testkit.CommanderIn(in.dir, coreexec.Runner{}), in.dir, *flags
	_, err := RunLocal(t.Context(), req)
	return in.bundle(), err
}
