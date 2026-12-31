package provenance_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/provenance"
)

// The footer of a change nobody looked at counts no file and does not say
// "reviewed".
func TestFooterOfAChangeNobodyLookedAt(t *testing.T) {
	for diff, want := range map[string][2]string{
		"": {"Written with [**Verdict ", "· 0 files"},
		"diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-a\n+b\n": {"Reviewed with [**Verdict ", "· 1 file"},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "full.diff"), []byte(diff), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := provenance.RenderFooter(&provenance.FooterOpts{Dir: dir, Root: dir, PublishFooter: core.FlagOn})
		if err != nil || !strings.Contains(got, want[0]) || !strings.Contains(got, want[1]) {
			t.Errorf("footer %q, %v, want %q", got, err, want)
		}
	}
}
