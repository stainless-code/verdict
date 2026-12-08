package lsp

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestVerifyLockRefusesALinkedStoreDirectory sweeps the server's one way to a
// bundle lock of its own.
func TestVerifyLockRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/lsp.lockBundle", linksweep.Writer{
		Write: func(ctx context.Context, root string) string {
			unlock, ref := lockBundle(ctx, filepath.Join(root, ".verdict", "state", "42"))
			if ref != nil {
				return ref.Message
			}
			unlock()
			return ""
		},
	})
}
