package backtest

import (
	"context"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestRevertLedgerRefusesALinkedStoreDirectory sweeps the reverts ledger.
func TestRevertLedgerRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/core/backtest.lockReverts", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			st := &state{root: root, req: &Request{}}
			if _, _, ref := st.storeReverts(nil); ref != nil {
				return ref.Message
			}
			return ""
		},
	})
}
