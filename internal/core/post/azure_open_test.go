package postcore

import "testing"

// TestAzureRecheckCountsAThreadWithoutAStatus keeps an anchored comment whose
// state Azure does not report in the approval recheck.
func TestAzureRecheckCountsAThreadWithoutAStatus(t *testing.T) {
	t.Parallel()
	thread := map[string]any{
		"threadContext": map[string]any{"filePath": "/a.go"},
		"comments":      []any{map[string]any{"id": float64(1), "commentType": "text", "content": "x"}},
	}
	if !azureOpenThread(thread) {
		t.Error("an anchored thread with no status reads resolved")
	}
}
