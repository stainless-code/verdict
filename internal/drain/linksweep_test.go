package drain

import (
	"context"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

func TestDrainLockRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/drain.acquireDrainLock", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			unlock, ref := acquireDrainLock(Request{Pr: "42", RepoRoot: root})
			if ref != nil {
				return ref.Message
			}
			unlock()
			return ""
		},
	})
}
