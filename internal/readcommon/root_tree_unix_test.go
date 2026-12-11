//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package readcommon_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testenv"
)

func pidAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func probeTreeFixture(t *testing.T) (ready string) {
	t.Helper()
	dir := t.TempDir()
	ready = filepath.Join(dir, "descendant.pid")
	body := "#!/bin/sh\n(\nwhile :; do :; done\n) &\necho $! > '" + ready + "'\nwait\n"
	fakeGit(t, body)
	return ready
}

func readPID(t *testing.T, path string) (int, bool) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		return 0, false
	}
	return pid, pidAlive(pid)
}

const probeBudget = time.Minute

func TestRepoRootCancellationKillsTheProbeTree(t *testing.T) {
	ready := probeTreeFixture(t)
	t.Chdir(t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	rootErr := make(chan error, 1)
	go func() { _, err := readcommon.RepoRootWithBudget(ctx, probeBudget); rootErr <- err }()

	var pid int
	testenv.Until(t, func() bool {
		found, alive := readPID(t, ready)
		pid = found
		return alive
	})
	t.Cleanup(func() {
		if pidAlive(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL) //nolint:errcheck // best-effort reap of a leaked fixture
		}
	})

	cancel()
	if err := <-rootErr; !errors.Is(err, readcommon.ErrRootUnresolved) {
		t.Fatalf("RepoRoot on cancel = %v, want ErrRootUnresolved", err)
	}
	testenv.Until(t, func() bool { return !pidAlive(pid) })
}

func fakeGit(t *testing.T, body string) {
	t.Helper()
	bin := t.TempDir()
	path := filepath.Join(bin, "git")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
}

func TestRepoRootRefusesCappedProbeOutput(t *testing.T) {
	t.Chdir(t.TempDir())
	fakeGit(t, `i=0
while [ $i -lt 5000 ]; do printf 'x'; i=$((i+1)); done
printf '\n'`)
	if root, err := readcommon.RepoRoot(t.Context()); !errors.Is(err, readcommon.ErrRootUnresolved) {
		t.Fatalf("RepoRoot with capped stdout = (%q, %v), want ErrRootUnresolved", root, err)
	}
}

func TestRepoRootBudgetForTestReplacesTheShippedBudget(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	fakeGit(t, "'"+sleep+"' 2\npwd")
	t.Chdir(t.TempDir())
	t.Cleanup(readcommon.RepoRootBudgetForTest(50 * time.Millisecond))
	if root, err := readcommon.RepoRoot(t.Context()); !errors.Is(err, readcommon.ErrRootUnresolved) {
		t.Fatalf("RepoRoot under a 50 ms budget = (%q, %v), want ErrRootUnresolved", root, err)
	}
}
