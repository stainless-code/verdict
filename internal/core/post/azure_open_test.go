package postcore

import (
	"testing"

	threadscore "github.com/stainless-code/verdict/internal/core/threads"
)

// TestAzureRecheckCountsAThreadWithoutAStatus keeps an anchored comment whose
// state Azure does not report in the approval recheck.
func TestAzureRecheckCountsAThreadWithoutAStatus(t *testing.T) {
	t.Parallel()
	thread := map[string]any{
		"threadContext": map[string]any{"filePath": "/a.go"},
		"comments":      []any{map[string]any{"id": float64(1), "commentType": "text", "content": "x"}},
	}
	if open, _ := threadscore.OpenCount(threadscore.LiveAzure([]map[string]any{thread})); open != 1 {
		t.Error("an anchored thread with no status reads resolved")
	}
}
