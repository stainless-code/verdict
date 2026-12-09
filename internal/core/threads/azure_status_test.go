package threadscore

import (
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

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

// TestFromAzureDecodedNumericStatus reads a numeric status the way fetch and
// threads decode the feed (jq.Decode keeps numbers as [json.Number]).
func TestFromAzureDecodedNumericStatus(t *testing.T) {
	t.Parallel()
	for status, resolved := range map[string]bool{"1": false, "2": true, "5": true, "42": false, "2.5": false} {
		got := FromAzure(decodedAzureFeed(t, status))
		if len(got) != 1 || got[0].Resolved != resolved {
			t.Errorf("status %s: %+v, want resolved=%v", status, got, resolved)
		}
	}
}

func decodedAzureFeed(t *testing.T, status string) []any {
	t.Helper()
	raw := `[{"id":1,"status":` + status + `,"threadContext":{"filePath":"/a.go"},` +
		`"comments":[{"id":1,"content":"x","publishedDate":"2026-11-01T00:00:00Z"}]}]`
	v, err := jq.Decode([]byte(raw))
	if err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	list, ok := v.([]any)
	if !ok {
		t.Fatalf("decode %s: %T, want a list", raw, v)
	}
	return list
}
