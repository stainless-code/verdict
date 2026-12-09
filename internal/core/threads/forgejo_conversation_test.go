package threadscore

import "testing"

func forgejoRow(id int, position, original int, created, login string) map[string]any {
	return map[string]any{
		"id": id, "pull_request_review_id": 7, "path": "a.go", "position": position,
		"original_position": original, "created_at": created, "body": login + " says", "user": map[string]any{"login": login},
	}
}

// TestFromForgejoGroupsAConversation: replies join their first comment, whose
// resolver is the conversation's state.
func TestFromForgejoGroupsAConversation(t *testing.T) {
	t.Parallel()
	root := forgejoRow(1, 4, 0, "2026-11-01T10:00:00Z", "ana")
	root["resolver"] = map[string]any{"login": "ana"}
	reply := forgejoRow(2, 4, 0, "2026-11-01T11:00:00Z", "bo")
	otherReview := forgejoRow(3, 4, 0, "2026-11-01T12:00:00Z", "cy")
	otherReview["pull_request_review_id"] = 8
	threads := FromForgejo(nil, []any{reply, root, otherReview}, "")
	if len(threads) != 2 {
		t.Fatalf("threads = %d, want one per conversation: %+v", len(threads), threads)
	}
	first := threads[0]
	if first.ID != "1" || !first.Resolved || first.Author != "ana" || len(first.Comments) != 2 || first.Comments[1].ID != "2" {
		t.Errorf("conversation = %+v, want root 1 resolved with reply 2", first)
	}
	if threads[1].ID != "3" || threads[1].Resolved {
		t.Errorf("second review's comment = %+v, want its own open thread", threads[1])
	}
}

// TestFromForgejoLeftSideIsNotOutdated: original_position is the old-side line,
// and the host reports no stale flag.
func TestFromForgejoLeftSideIsNotOutdated(t *testing.T) {
	t.Parallel()
	threads := FromForgejo(nil, []any{forgejoRow(1, 0, 3, "2026-11-01T10:00:00Z", "bo")}, "")
	if len(threads) != 1 {
		t.Fatalf("threads = %+v", threads)
	}
	got := threads[0]
	if got.Outdated || got.Side == nil || *got.Side != SideLeft || got.Line == nil || *got.Line != 3 {
		t.Errorf("left-side comment = %+v, want LEFT line 3, not outdated", got)
	}
}
