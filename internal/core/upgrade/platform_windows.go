//go:build windows

package upgrade

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"

	"github.com/stainless-code/verdict/internal/childenv"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	// errInvalidParameter is ERROR_INVALID_PARAMETER: OpenProcess on a PID
	// that has already exited.
	errInvalidParameter syscall.Errno = 87
	pathUnchangedExit                 = 3
	waitPollMillis                    = 100
)

func writableDir(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

func removePathMarker(ctx context.Context, _ map[string]string, installDir string) (string, bool, error) {
	script := "$d=$args[0]; $p=[Environment]::GetEnvironmentVariable('Path','User');" +
		"if ($null -eq $p) { exit 0 };" +
		"$parts=@($p -split ';' | Where-Object { $_ -ne '' -and $_ -ne $d });" +
		"if ($parts.Count -eq @($p -split ';').Count) { exit 3 };" +
		"[Environment]::SetEnvironmentVariable('Path', ($parts -join ';'), 'User')"
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script, installDir)
	cmd.WaitDelay = commandWaitDelay
	if err := childenv.Apply(cmd); err != nil {
		return "", false, jq.Sealed("update user PATH", err)
	}
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == pathUnchangedExit {
			return "user PATH", false, nil
		}
		return "", false, jq.Sealed("update user PATH", err)
	}
	return "user PATH", true, nil
}

func pid32(pid int) uint32 {
	return uint32(pid) //nolint:gosec // G115: Windows pids are 32-bit; --parent parses a positive pid
}

func waitProcess(ctx context.Context, pid int) error {
	handle, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, pid32(pid))
	if err != nil {
		if errors.Is(err, errInvalidParameter) {
			return nil
		}
		return jq.Sealed("open parent process", err)
	}
	defer func() { _ = syscall.CloseHandle(handle) }() //nolint:errcheck // handle cleanup; the wait outcome rules
	return waitOnHandle(ctx, handle)
}

func waitOnHandle(ctx context.Context, handle syscall.Handle) error {
	for {
		event, err := syscall.WaitForSingleObject(handle, waitPollMillis)
		if err != nil {
			return jq.Sealed("wait for parent", err)
		}
		if event == syscall.WAIT_OBJECT_0 {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return jq.Sealed("wait for parent", err)
		}
	}
}
