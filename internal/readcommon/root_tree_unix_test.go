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

// probeTreeFixture installs a git shim that reports a top level only after
// its descendant is running: it writes the descendant's pid to ready, then
// blocks on it. The descendant and the shim are shell builtins only, so the
// stub PATH stays self-sufficient.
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

// probeBudget is the cancellation fixture's probe budget: longer than
// [testenv.Until]'s bound, so the readiness wait decides the outcome and the
// shipped 5 s budget never does (a full-suite run once failed on a slow
// fixture shell, not on the group kill).
const probeBudget = time.Minute

// TestRepoRootCancellationKillsTheProbeTree proves cancellation reaches the
// probe's process group: the probe blocks on a live descendant, cancellation
// is issued only after the descendant is running, and the descendant is gone
// afterwards.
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

// fakeGit writes a git shim that runs body, so the probe's process behavior
// is observable end to end. The shim is a POSIX script, so it lives with the
// other unix-only fixtures here instead of failing generically on Windows.
func fakeGit(t *testing.T, body string) {
	t.Helper()
	bin := t.TempDir()
	path := filepath.Join(bin, "git")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
}

// TestRepoRootRefusesCappedProbeOutput proves a capped probe stream never
// answers with a truncated path: 4096+ bytes of "x" is not a checkout.
func TestRepoRootRefusesCappedProbeOutput(t *testing.T) {
	t.Chdir(t.TempDir())
	fakeGit(t, `i=0
while [ $i -lt 5000 ]; do printf 'x'; i=$((i+1)); done
printf '\n'`)
	if root, err := readcommon.RepoRoot(t.Context()); !errors.Is(err, readcommon.ErrRootUnresolved) {
		t.Fatalf("RepoRoot with capped stdout = (%q, %v), want ErrRootUnresolved", root, err)
	}
}

// TestRepoRootBudgetForTestReplacesTheShippedBudget proves the seam is what
// RepoRoot reads: a probe budget below what a git shim takes refuses it, one
// the shipped five seconds would have let finish.
func TestRepoRootBudgetForTestReplacesTheShippedBudget(t *testing.T) {
	// fakeGit leaves only the shim on PATH, so the shim names its sleep.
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
