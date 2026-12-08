package run

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestSpendWritersRefuseALinkedStoreDirectory sweeps run's two spend writes.
func TestSpendWritersRefuseALinkedStoreDirectory(t *testing.T) {
	at := func(root string) *state {
		return &state{req: &core.RunRequest{RepoRoot: root}}
	}
	linksweep.Run(t, "internal/core/run.acquireMonthlyLock", linksweep.Writer{
		Write: func(ctx context.Context, root string) string {
			unlock, ref := at(root).acquireMonthlyLock(ctx)
			if ref != nil {
				return ref.Message
			}
			unlock()
			return ""
		},
	})
	linksweep.Run(t, "internal/core/run.updateLedger", linksweep.Writer{
		Write: func(ctx context.Context, root string) string {
			dir := filepath.Join(root, ".verdict", "state", "42")
			ref := at(root).updateLedger(ctx, dir, func(rows []any) []any { return rows })
			if ref != nil {
				return ref.Message
			}
			return ""
		},
	})
}

// TestRetirementRefusesALinkedStoreDirectory sweeps the move that retires an
// earlier execution's artifacts.
func TestRetirementRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/core/run.retireArtifacts", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			if _, err := retireArtifacts(filepath.Join(root, ".verdict", "state", "42")); err != nil {
				return err.Error()
			}
			return ""
		},
	})
}
