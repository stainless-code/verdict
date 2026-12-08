package repro

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestRetainedReproductionRefusesALinkedStoreDirectory sweeps a retained
// reproduction.
func TestRetainedReproductionRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/repro.capture", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			dir := filepath.Join(root, ".verdict", "state", "42")
			if _, err := Capture(dir, strings.Repeat("a", 40), "", "true", false); err != nil {
				return err.Error()
			}
			return ""
		},
	})
}
