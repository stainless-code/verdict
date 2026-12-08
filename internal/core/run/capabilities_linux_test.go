package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mountEscape tries what a process holding capabilities can do to its own
// mounts: remount them writable and write outside the grants, then unmount what
// hides a credential and read it.
const mountEscape = "#!/bin/sh\n" +
	"for p in $(/usr/bin/awk '{print $5}' /proc/self/mountinfo); do /bin/mount -o remount,bind,rw \"$p\" 2>/dev/null; done\n" +
	"echo changed 2>/dev/null >\"$HOME/notes\" && echo wrote=notes\n" +
	"(cd /; for p in $(/usr/bin/awk -v h=\"$HOME\" '$5 != \"/\" && (index(h, $5) == 1 || index($5, h) == 1) {print $5}' " +
	"/proc/self/mountinfo | /usr/bin/sort -r); do /bin/umount -l \"$p\" 2>/dev/null; done)\n" +
	"case \"$(/bin/cat \"$HOME/.ssh/id_rsa\" 2>/dev/null)\" in *" + loginCanary + "*) echo read=.ssh/id_rsa;; esac\n" +
	"/bin/grep CapEff /proc/self/status\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

// TestReviewSandboxHoldsNoCapability launches a review that attacks its own
// mounts. Only a verdict run as root has capabilities for bwrap to hand on.
func TestReviewSandboxHoldsNoCapability(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	home := visibleTempDir(t)
	writeUnder(t, home, "notes", "original")
	writeUnder(t, home, filepath.Join(".ssh", "id_rsa"), loginCanary)
	_, ref, out := sandboxedRunAs(t, "pi", confinedRoot(t), home, mountEscape, "1")
	if ref != nil || !strings.Contains(out, "CapEff:\t0000000000000000\n") {
		t.Fatalf("the review holds a capability or did not run: %v\n%s", ref, out)
	}
	if strings.Contains(out, "wrote=") || strings.Contains(out, "read=") {
		t.Errorf("the review got past its mounts:\n%s", out)
	}
	kept, err := os.ReadFile(filepath.Join(home, "notes"))
	if err != nil || string(kept) != "original" {
		t.Errorf("a file outside the grants holds %q (%v), want it unchanged", kept, err)
	}
}
