package incident

import (
	"context"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestIncidentLedgerRefusesALinkedStoreDirectory sweeps the incident ledger.
func TestIncidentLedgerRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/incident.lock", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			_, _, err := Upsert(root, &Row{
				SchemaVersion: Version, Bundle: "42", Sha: "abcdef1", DetectedAt: "2026-01-02T03:04:05Z",
				Paths: []string{"a.go"},
			})
			if err != nil {
				return err.Error()
			}
			return ""
		},
	})
}
