package run

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

// ownBoxAgent stands in for a codex whose sandbox mounts over the names in
// $MOUNTS, in the folder it starts in, and creates those that are missing.
const ownBoxAgent = `#!/bin/sh
if [ "$1" = sandbox ]; then
  for name in $MOUNTS; do
    [ -d "$name" ] || { mkdir "$name" 2>/dev/null && rmdir "$name"; } ||
      { echo "error building bubblewrap command: $name" >&2; exit 1; }
  done
  [ -z "$BROKEN" ] || { echo "error: unrecognized subcommand" >&2; exit 2; }
  exit 0
fi
echo reviewing
echo x >planted 2>/dev/null && echo "wrote planted"
echo x >.codex/config.toml 2>/dev/null && echo "wrote .codex"
printf '%s' '` + reviewDoc + `' >.verdict/state/42/review.json
`

type ownBoxCase struct {
	mounts, env, refusal, warning string
	shell                         bool
}

// The copy is read-only, and an agent's own sandbox still starts in it. One
// that cannot is found before the review, and not by its failing commands.
func TestTheAgentsOwnSandboxStartsInTheReadOnlyCopy(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]ownBoxCase{
		"its mounts are there":              {mounts: ".agents .aws .codex .git"},
		"it wants another mount":            {mounts: ".codex .later", refusal: "error building bubblewrap command: .later"},
		"it wants another, in an open copy": {mounts: ".codex .later", shell: true},
		"it starts nowhere":                 {env: "BROKEN=1", warning: "could not check that the sandbox of codex starts (error: unrecognized subcommand)"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.check(t)
		})
	}
}

func (tc *ownBoxCase) check(t *testing.T) {
	t.Helper()
	host := &capturedHost{}
	req := request(confinedRoot(t), host)
	req.Agent, req.AllowUnsandboxedReview, req.AllowAgentShell, req.AllowShell = "codex", true, true, tc.shell
	req.LookPath = hostLook(plantStub(t, "codex", ownBoxAgent))
	req.Environ = append(req.Environ, "HOME="+t.TempDir(), "PATH="+os.Getenv("PATH"), "MOUNTS="+tc.mounts, tc.env)
	resp, ref := Run(t.Context(), req)
	out := host.output()
	if tc.refusal != "" {
		requireStoppedFirst(t, ref, out, tc.refusal)
		return
	}
	if ref != nil || strings.Contains(out, "wrote ") != tc.shell {
		t.Fatalf("refusal %v:\n%s", ref, out)
	}
	if tc.warning != "" && !slices.Contains(resp.Warnings, tc.warning) {
		t.Errorf("warnings %q, want %q", resp.Warnings, tc.warning)
	}
}

func requireStoppedFirst(t *testing.T, ref *core.RefusalError, out, why string) {
	t.Helper()
	if ref == nil || !strings.Contains(ref.Message, why) || !strings.Contains(ref.Message, "--allow-shell") {
		t.Errorf("refusal %v, want one that says %q", ref, why)
	}
	if strings.Contains(out, "reviewing") {
		t.Errorf("the review had started:\n%s", out)
	}
}
