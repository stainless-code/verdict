package threadscore_test

import (
	"testing"

	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/jq"
)

// TestGitHubOpenCountFailsClosed pins the shared malformed-node posture: only
// an exactly-true isResolved reads resolved; every other node counts as
// unresolved and is reported as unreadable.
func TestGitHubOpenCountFailsClosed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		nodes      string
		open       int
		unreadable int
	}{
		{"all resolved", `[{"isResolved":true},{"isResolved":true}]`, 0, 0},
		{"one unresolved", `[{"isResolved":false},{"isResolved":true}]`, 1, 0},
		{"null node", `[null]`, 1, 1},
		{"string node", `["open"]`, 1, 1},
		{"missing isResolved", `[{}]`, 1, 1},
		{"null isResolved", `[{"isResolved":null}]`, 1, 1},
		{"string isResolved", `[{"isResolved":"no"}]`, 1, 1},
	}
	for _, tc := range cases {
		open, unreadable := threadscore.OpenCount(threadscore.LiveGitHub(decodeNodes(t, tc.nodes)))
		if open != tc.open || unreadable != tc.unreadable {
			t.Errorf("%s: open %d unreadable %d; want %d and %d", tc.name, open, unreadable, tc.open, tc.unreadable)
		}
	}
}

func decodeNodes(t *testing.T, raw string) []any {
	t.Helper()
	doc, err := jq.Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	nodes, ok := doc.([]any)
	if !ok {
		t.Fatalf("fixture is not an array: %s", raw)
	}
	return nodes
}

// TestIdentityNeverMatchesAnEmptyKey: an account nobody could name owns
// nothing, and a host matched by id ignores display names.
func TestIdentityNeverMatchesAnEmptyKey(t *testing.T) {
	t.Parallel()
	byLogin := threadscore.Identity{Login: "ana"}
	byID := threadscore.Identity{Login: "Ana", ID: "u1", ByID: true}
	cases := []struct {
		name      string
		login, id string
		self      threadscore.Identity
		want      bool
	}{
		{"same login", "ana", "", byLogin, true},
		{"empty login", "", "", threadscore.Identity{}, false},
		{"same id", "someone", "u1", byID, true},
		{"same name, other id", "Ana", "u2", byID, false},
		{"same name, no id", "Ana", "", byID, false},
		{"unnamed self id", "Ana", "", threadscore.Identity{Login: "Ana", ByID: true}, false},
	}
	for _, tc := range cases {
		if got := tc.self.Is(tc.login, tc.id); got != tc.want {
			t.Errorf("%s: Is(%q, %q) = %v; want %v", tc.name, tc.login, tc.id, got, tc.want)
		}
	}
}

// TestBitbucketMalformedResolutionStaysOpen pins that only a resolution object
// says resolved, on the gates and on the captured feed alike.
func TestBitbucketMalformedResolutionStaysOpen(t *testing.T) {
	t.Parallel()
	for _, value := range []any{false, true, "resolved", []any{}, 1.0} {
		row := map[string]any{"id": 1.0, "inline": map[string]any{"path": "a.go"}, "resolution": value}
		live := threadscore.LiveBitbucket([]map[string]any{row})
		if open, unreadable := threadscore.OpenCount(live); open != 1 || unreadable != 1 {
			t.Errorf("resolution %v: open %d, unreadable %d, want 1 and 1", value, open, unreadable)
		}
		if feed := threadscore.FromBitbucket([]any{row}); len(feed) != 1 || feed[0].Resolved {
			t.Errorf("resolution %v: the feed reads %+v", value, feed)
		}
	}
}
