package extensioncore_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	extensioncore "github.com/stainless-code/verdict/internal/core/extension"
)

type warned []string

func (w *warned) Warn(msg string) { *w = append(*w, msg) }
func (*warned) Human(string)      {}
func (*warned) Diag(string)       {}

// bubblewrap's own PID namespace hides every other process; Seatbelt cannot,
// so the macOS run says so when verdict's environment holds a token.
func TestKitWarnsThatProcessEnvironmentsAreReadable(t *testing.T) {
	requireSandbox(t)
	ext := fixture(t, "exit 0")
	body, err := json.Marshal(map[string]any{"extensions": map[string]any{
		"t": map[string]any{"kind": "evidence", "path": ext.Path, "sha256": ext.SHA256},
	}})
	if err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(settings, body, 0o600); err != nil {
		t.Fatal(err)
	}
	var got warned
	_, err = extensioncore.Test(t.Context(), &extensioncore.TestRequest{
		Runtime: &core.Runtime{Commander: coreexec.Runner{}, Progress: &got}, RepoRoot: t.TempDir(), Name: "t",
		SettingsPath: settings, Runner: coreexec.Watchdog{},
		Environ: []string{"HOME=" + t.TempDir(), "GH_TOKEN=hunter2hunter2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	if runtime.GOOS == "darwin" {
		want = []string{"sandbox-exec cannot hide other processes' environments from an extension " +
			"(macOS kern.procargs2), and verdict's own environment carries GH_TOKEN — unset them, or run it " +
			"in a Linux VM (https://github.com/stainless-code/verdict/blob/main/docs/sandbox-limits.md#macos-other-processes-environments)"}
	}
	if !slices.Equal(got, want) {
		t.Errorf("warnings = %q, want %q", []string(got), want)
	}
}
