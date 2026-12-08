package config

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Git Bash spells HOME /c/Users/…, which is not absolute to a Windows program,
// and rewrites it to the Windows form for every one it starts: its users keep
// their settings file.
func TestSettingsPathStartedFromGitBash(t *testing.T) {
	const marker = "verdict-settings-path="
	if os.Getenv("VERDICT_TEST_PRINT_SETTINGS_PATH") == "1" {
		_, _ = os.Stdout.WriteString(marker + SettingsPath(os.Getenv("HOME"), "") + "\n")
		return
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bash, "-c",
		`HOME=/c/Users/dev VERDICT_TEST_PRINT_SETTINGS_PATH=1 "$1" '-test.run=^TestSettingsPathStartedFromGitBash$'`,
		"bash", self)
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := marker + `C:\Users\dev\.config\verdict\settings.json`
	if !strings.Contains(string(out), want) {
		t.Errorf("output = %q, want %q", out, want)
	}
}
