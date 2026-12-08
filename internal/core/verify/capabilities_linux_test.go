package verifycore

import (
	"os"
	"path/filepath"
	"testing"
)

// TestBwrapHoldsNoCapability runs a command that remounts its mounts writable
// and unmounts what hides a credential. Only a verdict run as root has
// capabilities for bwrap to hand on.
func TestBwrapHoldsNoCapability(t *testing.T) {
	requireBwrap(t)
	home := homeOutsideTmp(t)
	writeSandboxFile(t, filepath.Join(home, "notes"), "original")
	writeSandboxFile(t, filepath.Join(home, ".ssh", "id_rsa"), "secret")
	s := prepareSwapSandbox(t, home)
	res := runWrapped(t, s.sb, s.env, s.root,
		`for p in $(awk '{print $5}' /proc/self/mountinfo); do mount -o remount,bind,rw "$p" 2>/dev/null; done; `+
			`echo changed 2>/dev/null >"$HOME/notes"; `+
			`(cd /; for p in $(awk -v h="$HOME" '$5 != "/" && (index(h, $5) == 1 || index($5, h) == 1) {print $5}' `+
			`/proc/self/mountinfo | sort -r); do umount -l "$p" 2>/dev/null; done); `+
			`cat "$HOME/.ssh/id_rsa" 2>/dev/null; grep CapEff /proc/self/status`)
	const want = "CapEff:\t0000000000000000\n"
	if res.Stdout != want {
		t.Errorf("command = %d, stderr %q, stdout %q, want %q", res.ExitCode, res.Stderr, res.Stdout, want)
	}
	kept, err := os.ReadFile(filepath.Join(home, "notes"))
	if err != nil || string(kept) != "original" {
		t.Errorf("a file outside the grants holds %q (%v), want it unchanged", kept, err)
	}
}
