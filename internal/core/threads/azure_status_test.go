package threadscore

import "testing"

// TestFromAzureStatusSpellings reads the numeric spelling like the name, and
// anything unsettled as open.
func TestFromAzureStatusSpellings(t *testing.T) {
	t.Parallel()
	thread := func(status any) any {
		m := map[string]any{
			"id": 1, "threadContext": map[string]any{"filePath": "/a.go"},
			"comments": []any{map[string]any{"id": 1, "content": "x", "publishedDate": "2026-11-01T00:00:00Z"}},
		}
		if status != nil {
			m["status"] = status
		}
		return m
	}
	for name, tc := range map[string]struct {
		status   any
		resolved bool
	}{
		"missing": {nil, false}, "unknown": {"unknown", false}, "active number": {float64(1), false},
		"fixed number": {float64(2), true}, "fixed": {"fixed", true},
	} {
		got := FromAzure([]any{thread(tc.status)})
		if len(got) != 1 || got[0].Resolved != tc.resolved {
			t.Errorf("%s: %+v, want resolved=%v", name, got, tc.resolved)
		}
	}
}
