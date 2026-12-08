package drain

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestReplyLedgerRefusesALinkedStoreDirectory sweeps the drain reply ledger.
func TestReplyLedgerRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/core/drain.AppendLedger", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			path := filepath.Join(root, ".verdict", "state", "42", "drain.replies.json")
			if err := AppendLedger(path, &LedgerEntry{}); err != nil {
				return err.Error()
			}
			return ""
		},
	})
}
