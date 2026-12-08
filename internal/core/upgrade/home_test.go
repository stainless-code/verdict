package upgrade

import (
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

// The installer's receipt under HOME is what lets upgrade replace a binary, so
// a checkout must not be able to supply one.
func TestARelativeHomeNamesNoInstallDir(t *testing.T) {
	t.Setenv("HOME", "rel")
	t.Setenv("USERPROFILE", "rel")
	req := &Request{Runtime: &core.Runtime{Env: map[string]string{"HOME": "rel"}}}
	if got := req.installDir(); got != "" {
		t.Errorf("installDir = %q, want none", got)
	}
}
