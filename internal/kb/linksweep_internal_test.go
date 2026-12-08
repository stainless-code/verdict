package kb

import (
	"context"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestKBWritersRefuseALinkedStoreDirectory sweeps the knowledge base's lock and
// its joins log.
func TestKBWritersRefuseALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/kb.acquireLock", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			unlock, err := Lock(root)
			if err != nil {
				return err.Error()
			}
			unlock()
			return ""
		},
	})
	linksweep.Run(t, "internal/kb.appendJoin", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			if err := (&Ctx{Root: root}).appendJoin("{}\n"); err != nil {
				return err.Error()
			}
			return ""
		},
	})
}
