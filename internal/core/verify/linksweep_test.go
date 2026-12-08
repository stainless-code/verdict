package verifycore

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestReceiptBundleRefusesALinkedStoreDirectory sweeps the handle a verify
// receipt is written through.
func TestReceiptBundleRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/core/verify.openBundle", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			handle, ref := openBundle(filepath.Join(root, ".verdict", "state", "42"))
			if ref != nil {
				return ref.Message
			}
			handle.close()
			return ""
		},
	})
}
