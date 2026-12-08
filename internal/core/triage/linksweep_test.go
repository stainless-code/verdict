package triagecore

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestTriageRefusesALinkedStoreDirectory sweeps one finding's flip, from the
// bundle's resolution through its lock and write.
func TestTriageRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/core/triage.lockBundle", linksweep.Writer{
		Seed: func(root string) error {
			path := filepath.Join(root, ".verdict", "state", "42", "findings.json")
			return os.WriteFile(path, []byte("["+testWithheld+"]"), 0o600)
		},
		Write: func(ctx context.Context, root string) string {
			req := withheldRequest(root, false)
			req.Pr = "42"
			if _, ref := Run(ctx, req); ref != nil {
				return ref.Message
			}
			return ""
		},
	})
}
