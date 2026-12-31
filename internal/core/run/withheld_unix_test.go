//go:build darwin || linux

package run

import (
	"path/filepath"
	"strings"
	"testing"
)

// searchCopy fails at its end: an agent that exits 0 without a review is
// started again, and would report twice.
const searchCopy = `#!/bin/sh
/usr/bin/grep -rl CANARY- "$PWD/.." 2>/dev/null | /usr/bin/sed 's/^/LEAKED /'
/usr/bin/grep -l "package after" src/main.go .verdict/state/42/full.diff | /usr/bin/sed 's/^/SHOWN /'
exit 7
`

func TestNoSecretOfTheRuleReachesTheSandboxedCopy(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	for _, state := range secretStates[:3] {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			assertSandboxedCopyClean(t, state)
		})
	}
}

func assertSandboxedCopyClean(t *testing.T, state string) {
	t.Helper()
	_, ref, log := sandboxedRun(t, secretRoot(t, state), t.TempDir(), searchCopy)
	if ref == nil || ref.Code != codeAgentFailed {
		t.Errorf("refusal = %v, want only the failure the stub ends with", ref)
	}
	if strings.Contains(log, "LEAKED ") {
		t.Errorf("the copy holds secrets:\n%.2000s", log)
	}
	if got := strings.Count(log, "SHOWN "); got != 2 {
		t.Errorf("the copy shows %d of the 2 reviewed files:\n%.2000s", got, log)
	}
}

// A caller such as the SDK or loop may name the repository by a path with a
// link in it, and macOS has one in every temp folder.
func TestReviewFolderBelowALinkIsReadForSecrets(t *testing.T) {
	t.Parallel()
	link := filepath.Join(t.TempDir(), "link")
	mustSymlink(t, secretRoot(t, "committed"), link)
	w, err := newWithheld(bundleDir(link))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := w.covers("away/note-00.txt"); !ok {
		t.Error("the renamed secret of the change is not known")
	}
}
