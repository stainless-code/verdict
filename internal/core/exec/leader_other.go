//go:build !linux && !darwin

package exec

import osexec "os/exec"

type heldLeader struct {
	proc  *osexec.Cmd
	ended error
}

func holdLeader(proc *osexec.Cmd) (*heldLeader, error) { return &heldLeader{proc: proc}, nil }

func (*heldLeader) started() {}

func (*heldLeader) abandon() {}

func (h *heldLeader) await() { h.ended = h.proc.Wait() }

func (h *heldLeader) collect() error { return h.ended }
