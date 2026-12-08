//go:build unix

package exec_test

import (
	"os/user"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
)

func TestBothRunnersGiveAChildAnAbsoluteHome(t *testing.T) {
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	own := t.TempDir()
	for _, runner := range []core.Commander{coreexec.Runner{}, coreexec.Watchdog{}} {
		for given, want := range map[string]string{
			"UNRELATED=1": account.HomeDir,
			"HOME=rel":    account.HomeDir,
			"HOME=" + own: own,
		} {
			assertChildHome(t, runner, own, given, want)
		}
	}
}

func assertChildHome(t *testing.T, runner core.Commander, dir, given, want string) {
	t.Helper()
	res, err := runner.Run(t.Context(), &core.Command{
		Argv: []string{"/bin/sh", "-c", `printf %s "$HOME"`}, Env: []string{given}, Dir: dir,
	})
	if err != nil || res.Stdout != want {
		t.Errorf("%T with %q: the child's HOME = %q (err %v), want %q", runner, given, res.Stdout, err, want)
	}
}
