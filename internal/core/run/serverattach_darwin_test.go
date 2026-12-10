//go:build darwin

package run

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// attachServerStandIn is a stand-in opencode for the wrapper script alone: its
// `serve` prints the readiness line, ignores its standard input as opencode
// 2.5.1's does, and on SIGTERM either exits (the default) or, with
// STUB_IGNORE_TERM set, keeps running; its `run` exits 7.
const attachServerStandIn = "#!/bin/sh\n" +
	"if [ \"$1\" = serve ]; then\n" +
	"  if [ -n \"$STUB_IGNORE_TERM\" ]; then trap '' TERM; else trap 'exit 0' TERM; fi\n" +
	"  echo \"{\\\"url\\\":\\\"http://127.0.0.1:$6\\\"}\"\n" +
	"  while :; do /bin/sleep 0.05; done\n" +
	"fi\n" +
	"exit 7\n"

// runAttachScript runs the wrapper script for the shipped opencode row around
// the stand-in, outside any sandbox, with a private TMPDIR, and returns that
// directory, the script's exit code, and the server's pid.
func runAttachScript(t *testing.T, env ...string) (dir string, code, pid int) {
	t.Helper()
	bin := plantStub(t, "opencode", attachServerStandIn)
	tmp := t.TempDir()
	argv := attachArgv(openCodeLaunch(t), []string{bin, "run", "the prompt"}, 50123)
	cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
	cmd.Env = append([]string{"TMPDIR=" + tmp, "PATH=/usr/bin:/bin"}, env...)
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatalf("the script did not run: %v", err)
	}
	dir = filepath.Join(tmp, "attach")
	raw, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatalf("the server's pid was never recorded: %v", err)
	}
	pid, err = strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("the server's pid is %q: %v", raw, err)
	}
	return dir, code, pid
}

// exists reports whether path exists.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// gone reports whether no process has pid any more.
func gone(pid int) bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }

// TestAttachScriptEndsTheServerWithSIGTERM pins the graceful path: once the
// client exits, the script ends the server with SIGTERM and finds it exited,
// so the SIGKILL fallback leaves no `killed` marker, the server is gone when
// the script returns, and the client's exit status is the script's. The
// stand-in ignores a closed stdin as opencode 2.5.1 does, so closing the pipe
// alone would leave it running until the fallback.
func TestAttachScriptEndsTheServerWithSIGTERM(t *testing.T) {
	t.Parallel()
	dir, code, pid := runAttachScript(t)
	if code != 7 {
		t.Errorf("the script exited %d, want the client's 7", code)
	}
	if !exists(filepath.Join(dir, "exited")) {
		t.Error("the server never reported its exit")
	}
	if exists(filepath.Join(dir, "killed")) {
		t.Error("the server had to be killed: SIGTERM did not end it")
	}
	if !gone(pid) {
		t.Errorf("the server (pid %d) outlived the script", pid)
	}
}

// TestAttachScriptKillsAServerThatIgnoresSIGTERM pins the fallback: a server
// that outlasts the grace is killed, marked, and gone when the script returns.
func TestAttachScriptKillsAServerThatIgnoresSIGTERM(t *testing.T) {
	t.Parallel()
	dir, code, pid := runAttachScript(t, "STUB_IGNORE_TERM=1")
	if code != 7 {
		t.Errorf("the script exited %d, want the client's 7", code)
	}
	if !exists(filepath.Join(dir, "killed")) {
		t.Error("a server that ignored SIGTERM was not marked as killed")
	}
	if !gone(pid) {
		t.Errorf("the server (pid %d) outlived the script", pid)
	}
}
