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

// TestLiveAzureUnreadableStatus: an inline thread whose status is none Azure
// defines is open and unreadable, which a count reports beside the open ones. A
// general thread carries no resolution, so it is never unreadable.
func TestLiveAzureUnreadableStatus(t *testing.T) {
	t.Parallel()
	inline := func(status any) map[string]any {
		m := map[string]any{
			"id": 1, "threadContext": map[string]any{"filePath": "/a.go"},
			"comments": []any{map[string]any{"id": 1, "content": "x", "commentType": "text"}},
		}
		if status != nil {
			m["status"] = status
		}
		return m
	}
	for name, tc := range map[string]azureStatusCase{
		"missing": {nil, true, 1}, "unknown": {"unknown", true, 1}, "weird": {"weird", true, 1}, "number zero": {float64(0), true, 1},
		"active": {"active", false, 1}, "pending number": {float64(6), false, 1}, "fixed": {"fixed", false, 0}, "by design": {"byDesign", false, 0},
	} {
		checkAzureStatus(t, name, inline(tc.status), tc)
	}
	general := map[string]any{"id": 2, "comments": []any{map[string]any{"id": 1, "content": "x", "commentType": "text"}}}
	if open, unreadable := OpenCount(LiveAzure([]map[string]any{general})); open != 0 || unreadable != 0 {
		t.Errorf("a general thread counted %d open, %d unreadable", open, unreadable)
	}
}

type azureStatusCase struct {
	status     any
	unreadable bool
	open       int
}

func checkAzureStatus(t *testing.T, name string, thread map[string]any, tc azureStatusCase) {
	t.Helper()
	open, unreadable := OpenCount(LiveAzure([]map[string]any{thread}))
	if open != tc.open || (unreadable == 1) != tc.unreadable {
		t.Errorf("%s: open %d, unreadable %d; want %d, %v", name, open, unreadable, tc.open, tc.unreadable)
	}
}
