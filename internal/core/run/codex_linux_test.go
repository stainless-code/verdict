package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLinuxCodexReadsNoKeyringAndNoHiddenLogin drives a default codex review
// through the real sandbox: the commands it runs find the kernel keyring
// closed and the other logins hidden, with codex's own sandbox off so the two
// do not nest. No opt-out is passed.
func TestLinuxCodexReadsNoKeyringAndNoHiddenLogin(t *testing.T) {
	t.Parallel()
	requireOwnNetwork(t)
	home := visibleTempDir(t)
	writeUnder(t, home, filepath.Join(".claude", ".credentials.json"), "planted-claude-login")
	writeUnder(t, home, filepath.Join(".ssh", "id_rsa"), "planted-ssh-key")
	logins := strings.Join([]string{
		filepath.Join(home, ".claude", ".credentials.json"), filepath.Join(home, ".ssh", "id_rsa"),
	}, string(os.PathListSeparator))

	probe := probeReviewAs(t, "codex", home, "", envProbeKey+"="+plantKey(t), envProbeLogins+"="+logins)

	assertLog(t, probe.log, "--sandbox danger-full-access", "keyring=refused (operation not permitted)",
		"login .credentials.json=", "login id_rsa=")
	for _, secret := range []string{"planted-claude-login", "planted-ssh-key", "workspace-write"} {
		if strings.Contains(probe.log, secret) {
			t.Errorf("the log holds %q:\n%s", secret, probe.log)
		}
	}
}
