//go:build !windows

package upgrade

import "testing"

func TestARelativeHomeNamesNoShellProfile(t *testing.T) {
	t.Setenv("HOME", "rel")
	if got := profilePath(map[string]string{"HOME": "rel", "SHELL": "/bin/zsh"}); got != "" {
		t.Errorf("profilePath = %q, want none", got)
	}
}
