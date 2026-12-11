//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package incident

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/storelock"
	"github.com/stainless-code/verdict/internal/testenv"
)

const (
	lockHolderEnv = "VERDICT_INCIDENT_LOCK_ROOT"
	lockHeldLine  = "held"
)

func TestLockHolderProcess(t *testing.T) {
	root := os.Getenv(lockHolderEnv)
	if root == "" {
		t.Skip("helper process for the lock tests")
	}
	release, err := lock(root, lockWait)
	if err != nil {
		t.Fatalf("helper lock: %v", err)
	}
	defer release()
	fmt.Println(lockHeldLine)
	time.Sleep(time.Hour)
}

func holdLock(t *testing.T, root string) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestLockHolderProcess$")
	cmd.Env = append(testenv.Base(nil), lockHolderEnv+"="+root)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the holder: %v", err)
	}
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || strings.TrimSpace(line) != lockHeldLine {
		t.Fatalf("the holder never reported the lock (%q, %v)", line, err)
	}
	return cmd
}

func TestStoppedHolderKeepsTheLock(t *testing.T) {
	root := t.TempDir()
	seeded := ledgerLine(shaA, "src/a.ts", "2026-11-14T00:00:00Z") + "\n"
	writeStore(t, root, seeded)
	cmd := holdLock(t, root)
	defer func() {
		_ = cmd.Process.Kill() //nolint:errcheck // the holder may have exited already
		_ = cmd.Wait()         //nolint:errcheck // a killed holder's exit says nothing about the lock
	}()

	if err := cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatalf("stop the holder: %v", err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(storelock.LockPath(path(root)), past, past); err != nil {
		t.Fatal(err)
	}
	release, err := lock(root, 20*time.Millisecond)
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("lock over a stopped holder = %v; want ErrBusy", err)
	}
	if release != nil {
		t.Fatal("a refused lock returned a release")
	}
	if got := readStore(t, root); got != seeded {
		t.Fatalf("a refused lock moved the ledger: %q", got)
	}
}

func TestKilledHolderReleasesTheLock(t *testing.T) {
	root := t.TempDir()
	mkdirStore(t, root)
	cmd := holdLock(t, root)

	if _, err := lock(root, 20*time.Millisecond); !errors.Is(err, ErrBusy) {
		t.Fatalf("lock under a live holder = %v; want ErrBusy", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill the holder: %v", err)
	}
	_ = cmd.Wait() //nolint:errcheck // a killed holder's exit says nothing about the lock

	release, err := lock(root, lockWait)
	if err != nil {
		t.Fatalf("lock after the holder was killed: %v", err)
	}
	release()
}
