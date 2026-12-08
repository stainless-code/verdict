//go:build darwin || linux

package run

import (
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
)

// TestReviewAllowanceIgnoresARelativeConfigHome: the launch anchors the
// agent's configuration directories where verdict runs, which must not decide
// whose settings open the sandbox.
func TestReviewAllowanceIgnoresARelativeConfigHome(t *testing.T) {
	base := mustResolve(t, t.TempDir())
	t.Chdir(base)
	writeUnder(t, base, "cfg/verdict/settings.json", `{"sandbox":{"loopback_ports":[11434]}}`)
	home := visibleTempDir(t)
	writeUnder(t, home, ".config/verdict/settings.json", `{"sandbox":{"loopback_ports":[1234]}}`)
	row, ok := agentcatalog.Lookup("claude")
	if !ok {
		t.Fatal("no claude row")
	}
	st := &state{req: &core.RunRequest{
		Environ: []string{"HOME=" + home, "XDG_CONFIG_HOME=cfg"}, Print: true,
		Checkout: confinedRoot(t),
		LookPath: func(name string) (string, error) {
			if path, err := exec.LookPath(name); err == nil {
				return path, nil
			}
			return filepath.Join(base, name), nil
		},
	}}
	box, why, err := st.buildBox(t.Context(), row.Launch)
	if err != nil {
		t.Fatal(err)
	}
	if why != "" {
		t.Skipf("no review sandbox here: %s", why)
	}
	if !slices.Equal(box.loopbackPorts, []int{1234}) {
		t.Errorf("loopback ports = %v, want the [1234] of HOME's settings", box.loopbackPorts)
	}
}
