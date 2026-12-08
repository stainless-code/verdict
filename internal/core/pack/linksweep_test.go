package pack

import (
	"context"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestPackRootRefusesALinkedStoreDirectory sweeps the handle every vendored
// pack is written through.
func TestPackRootRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/core/pack.openPacksRoot", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			handle, _, ref := openPacksRoot(root)
			if ref != nil {
				return ref.Message
			}
			if err := handle.Close(); err != nil {
				return err.Error()
			}
			return ""
		},
	})
}
