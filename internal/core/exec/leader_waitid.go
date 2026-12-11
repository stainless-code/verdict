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

type heldLeader struct {
	proc          *osexec.Cmd
	copied        chan error
	drain         error
	reads, writes []*os.File
	sinks         []io.Writer
}

func holdLeader(proc *osexec.Cmd) (*heldLeader, error) {
	h := &heldLeader{proc: proc}
	together := sameWriter(proc.Stdout, proc.Stderr)
	stdout, err := h.pipe(proc.Stdout)
	if err != nil {
		return nil, err
	}
	proc.Stdout = stdout
	if together {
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

func sameWriter(a, b io.Writer) (same bool) {
	defer func() {
		if recover() != nil {
			same = false
		}
	}()
	return a != nil && a == b
}

func (h *heldLeader) started() {
	closeAll(h.writes)
	h.copied = make(chan error, len(h.reads))
	for i, r := range h.reads {
		go func() {
			_, err := io.Copy(h.sinks[i], r)
			_ = r.Close()
			h.copied <- err
		}()
	}
}

func (h *heldLeader) abandon() {
	closeAll(h.writes)
	closeAll(h.reads)
}

func closeAll(files []*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}

func (h *heldLeader) await() {
	waitExited(h.proc.Process.Pid)
	h.drainOutput()
}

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

func (h *heldLeader) collect() error {
	if err := h.proc.Wait(); err != nil {
		return err //nolint:wrapcheck // the callers read Wait's own error
	}
	return h.drain
}

const stoppedPoll = 10 * time.Millisecond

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

func treeSignalable(cmd *osexec.Cmd) bool {
	return cmd.Process != nil && membersLeft(cmd.Process)
}
