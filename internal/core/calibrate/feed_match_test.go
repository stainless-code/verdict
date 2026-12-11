package calibratecore

import (
	"testing"

	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/jq"
)

func markedThread(author string, resolved bool) threadscore.Thread {
	sig := matchSig
	return threadscore.Thread{
		Path: "notes.txt", Resolved: resolved, Author: author, FindingSig: &sig,
		Comments: []threadscore.Comment{{Author: author, Body: matchPosted}},
	}
}

func TestStoredOutcomesMatchPostedComments(t *testing.T) {
	t.Parallel()
	entry := jq.NewObj("kind", "inline", "path", "notes.txt", "sig", matchSig,
		"body", "Claim with enough substance.", "status", "open", "severity", "important")
	for name, tc := range map[string]struct {
		want    string
		threads []threadscore.Thread
	}{
		"posted":       {want: "open", threads: []threadscore.Thread{markedThread("me", false)}},
		"posted twice": {want: "open", threads: []threadscore.Thread{markedThread("me", true), markedThread("me", false)}},
		"two accounts": {
			want:    "unknown",
			threads: []threadscore.Thread{markedThread("me", true), markedThread("someone-else", false)},
		},
	} {
		for _, provider := range []string{"github", "gitlab"} {
			rows := StoredOutcomes([]any{entry}, &threadscore.File{Provider: provider, Threads: tc.threads})
			if len(rows) != 1 || rows[0].Outcome != tc.want {
				t.Errorf("%s/%s: rows = %+v, want %s", provider, name, rows, tc.want)
			}
		}
	}
}

func TestStoredOutcomesIgnoreAMarkedReply(t *testing.T) {
	t.Parallel()
	entry := jq.NewObj("kind", "inline", "path", "notes.txt", "sig", matchSig,
		"body", "Claim with enough substance.", "status", "open", "severity", "important")
	thread := markedThread("me", false)
	thread.Comments = []threadscore.Comment{{Author: "bo", Body: "a question"}, {Author: "bo", Body: matchPosted}}
	for _, provider := range []string{"github", "gitlab"} {
		rows := StoredOutcomes([]any{entry}, &threadscore.File{Provider: provider, Threads: []threadscore.Thread{thread}})
		if len(rows) != 1 || rows[0].Outcome != "unknown" {
			t.Errorf("%s: rows = %+v, want unknown", provider, rows)
		}
	}
}
