package readcommon

import (
	"context"
	"time"
)

func RepoRootWithBudget(ctx context.Context, budget time.Duration) (string, error) {
	return repoRoot(ctx, budget)
}
