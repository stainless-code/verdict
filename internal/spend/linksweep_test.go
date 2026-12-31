package spend

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

func TestTheLockOfTheMonthRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/spend.LockMonth", linksweep.Writer{
		Write: func(ctx context.Context, root string) string {
			unlock, err := LockMonth(ctx, filepath.Join(root, ".verdict", "state", "monthly-spend"))
			if err != nil {
				return err.Error()
			}
			unlock()
			return ""
		},
	})
}
