//go:build linux || darwin

package exec

import (
	"cmp"
	"io"
	"os"
	osexec "os/exec"
	"syscall"
	"time"
	"unsafe"
)

// heldLeader keeps a command's leader uncollected while anything may still
// signal its process group: until it is collected, the kernel can give neither
// its pid nor its group id to another process. [osexec.Cmd.Wait] collects the
// leader as soon as it exits, so the output is drained here, through pipes of
// verdict's own, and Wait is called last.
type heldLeader struct {
	proc   *osexec.Cmd
	copied chan error
	// drain is what ended the output, as Wait would report it.
	drain         error
	reads, writes []*os.File
	sinks         []io.Writer
}

// holdLeader takes over proc's output. Call it with Stdout and Stderr set and
// before Start, then started or abandon.
func holdLeader(proc *osexec.Cmd) (*heldLeader, error) {
	h := &heldLeader{proc: proc}
	together := sameWriter(proc.Stdout, proc.Stderr)
	stdout, err := h.pipe(proc.Stdout)
	if err != nil {
		return nil, err
	}
	proc.Stdout = stdout
	if together {
		// One pipe, so the two streams keep their order.
		proc.Stderr = stdout
		return h, nil
	}
	stderr, err := h.pipe(proc.Stderr)
	if err != nil {
		h.abandon()
		return nil, err
	}
	proc.Stderr = stderr
	return h, nil
}

// pipe returns what the child writes to in place of w: w itself when the child
// can take it as it is.
func (h *heldLeader) pipe(w io.Writer) (io.Writer, error) {
	if _, isFile := w.(*os.File); isFile || w == nil {
		return w, nil
	}
	r, child, err := os.Pipe()
	if err != nil {
		return nil, watchdogError("pipe the command's output: " + err.Error())
	}
	h.reads, h.writes, h.sinks = append(h.reads, r), append(h.writes, child), append(h.sinks, w)
	return child, nil
}

// sameWriter reports whether a and b are one writer. Two of an uncomparable
// type are not.
func sameWriter(a, b io.Writer) (same bool) {
	defer func() {
		if recover() != nil {
			same = false
		}
	}()
	return a != nil && a == b
}

// started closes the child's ends and begins the copies.
func (h *heldLeader) started() {
	closeAll(h.writes)
	h.copied = make(chan error, len(h.reads))
	for i, r := range h.reads {
		go func() {
			_, err := io.Copy(h.sinks[i], r)
			_ = r.Close() // a sink that failed must not leave the child blocked
			h.copied <- err
		}()
	}
}

// abandon closes every end of a command that did not start.
func (h *heldLeader) abandon() {
	closeAll(h.writes)
	closeAll(h.reads)
}

func closeAll(files []*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}

// await returns once the leader is over and its output has ended, with
// waitDelay bounding a process that holds a pipe open. The leader is not
// collected.
func (h *heldLeader) await() {
	waitExited(h.proc.Process.Pid)
	h.drainOutput()
}

// drainOutput waits for the copies, closing the pipes under those a process
// still holds open after waitDelay.
func (h *heldLeader) drainOutput() {
	late := time.NewTimer(waitDelay)
	defer late.Stop()
	for left := len(h.reads); left > 0; left-- {
		select {
		case err := <-h.copied:
			h.drain = cmp.Or(h.drain, err)
		case <-late.C:
			closeAll(h.reads)
			for ; left > 0; left-- {
				<-h.copied //nolint:errcheck // ErrWaitDelay stands for what the closed pipes report
			}
			h.drain = osexec.ErrWaitDelay
			return
		}
	}
}

// collect collects the leader and returns what Wait would have.
func (h *heldLeader) collect() error {
	if err := h.proc.Wait(); err != nil {
		return err //nolint:wrapcheck // the callers read Wait's own error
	}
	return h.drain
}

// stoppedPoll paces the looks at a stopped leader, which macOS reports to a
// wait that asked only for exits (https://go.dev/issue/19314).
const stoppedPoll = 10 * time.Millisecond

// waitExited blocks until the child pid is over, collecting nothing. A child
// that cannot be waited on reads as over: collecting it says why.
func waitExited(pid int) {
	for {
		var info siginfo
		_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, idPID, uintptr(pid),
			uintptr(unsafe.Pointer(&info)), syscall.WEXITED|syscall.WNOWAIT, 0, 0)
		switch {
		case errno == syscall.EINTR:
		case errno != 0 || info.code >= cldExited && info.code <= cldDumped:
			return
		default:
			time.Sleep(stoppedPoll)
		}
	}
}

// treeSignalable reports whether the process group of an exited leader still
// has a process other than that leader.
func treeSignalable(cmd *osexec.Cmd) bool {
	return cmd.Process != nil && membersLeft(cmd.Process)
}
