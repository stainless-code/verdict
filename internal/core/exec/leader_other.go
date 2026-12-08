//go:build !linux && !darwin

package exec

import osexec "os/exec"

// heldLeader is [osexec.Cmd.Wait] where verdict cannot watch a child exit
// without collecting it. Windows ends a job object, which names no pid, and no
// release ships for the other systems.
type heldLeader struct {
	proc  *osexec.Cmd
	ended error
}

func holdLeader(proc *osexec.Cmd) (*heldLeader, error) { return &heldLeader{proc: proc}, nil }

func (*heldLeader) started() {}

func (*heldLeader) abandon() {}

func (h *heldLeader) await() { h.ended = h.proc.Wait() }

func (h *heldLeader) collect() error { return h.ended }
