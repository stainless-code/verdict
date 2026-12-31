package testkit

import (
	"cmp"
	"context"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
)

// CommanderIn has runner start programs in dir, unless a command names a folder
// of its own. A test that uses it needs no t.Chdir and can run beside others.
func CommanderIn(dir string, runner coreexec.Runner) core.Commander {
	return &commanderIn{dir: dir, Runner: runner}
}

type commanderIn struct {
	dir string
	coreexec.Runner
}

func (c *commanderIn) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	in := *cmd
	in.Dir = cmp.Or(in.Dir, c.dir)
	return c.Runner.Run(ctx, &in) //nolint:wrapcheck // the runner's own
}

// Folder is a new temporary folder, spelled as it is on the disk. The one that
// [testing.T.TempDir] names can lie behind a link, as on macOS, or have a
// short name on Windows, and a test that starts in no folder has to give the
// real one.
func Folder(tb testing.TB) string {
	tb.Helper()
	dir, err := filepath.EvalSymlinks(tb.TempDir())
	if err != nil {
		tb.Fatal(err)
	}
	return dir
}
