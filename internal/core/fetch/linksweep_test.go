package fetchcore

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestConsentReceiptRefusesALinkedStoreDirectory sweeps the consented-run
// receipt.
func TestConsentReceiptRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/core/fetch.writeBudgetReceipt", linksweep.Writer{
		Write: func(ctx context.Context, root string) string {
			dir := filepath.Join(root, ".verdict", "state", "42")
			ref, _ := writeArmed(ctx, dir, &budgetState{receiptNeeded: true, estTier: "standard"})
			if ref != nil {
				return ref.Message
			}
			return ""
		},
	})
}

// TestContextCopiesRefuseALinkedStoreDirectory sweeps the context files, which
// are written through a handle on the bundle.
func TestContextCopiesRefuseALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/core/fetch.writeContextFiles", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			dir := filepath.Join(root, ".verdict", "state", "42")
			files := []contextFile{{source: "notes.md", role: "context", body: []byte("notes")}}
			if err := writeContextFiles(dir, files, "2026-01-02T03:04:05Z"); err != nil {
				return err.Error()
			}
			return ""
		},
	})
}
