package readcommon_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/readcommon"
)

func writeReceipt(t *testing.T, dir, name, body string) {
	t.Helper()
	if body == "" {
		return
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func judgedSuffix(reviews *readcommon.StoredReceipts) string {
	if receipt := reviews.Judged(); receipt != nil {
		return receipt.Suffix
	}
	return ""
}

func TestOneReviewIsJudged(t *testing.T) {
	t.Parallel()
	const (
		early = `"2026-01-01T00:00:00Z"`
		late  = `"2026-01-02T00:00:00Z"`
	)
	posted := func(head, at string) string { return `{"head":"` + head + `","posted_at":` + at + `}` }
	recorded := func(head, at string) string { return `{"head":"` + head + `","recorded_at":` + at + `}` }
	for _, tc := range []struct{ name, post, record, judged, broken string }{
		{name: "none"},
		{name: "only posted", post: posted("now", early), judged: "/post.json"},
		{name: "recorded later", post: posted("now", early), record: recorded("now", late), judged: "/record.json"},
		{name: "posted later", post: posted("now", late), record: recorded("now", early), judged: "/post.json"},
		{name: "the later one covers an older head", post: posted("old", late), record: recorded("now", early), judged: "/record.json"},
		{name: "both cover older heads", post: posted("old", early), record: recorded("older", late), judged: "/record.json"},
		{name: "the posted one is cut", post: `{"head":"no`, record: recorded("now", early), broken: "post.json"},
		{name: "the recorded one is no object", post: posted("now", early), record: `[]`, broken: "record.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeReceipt(t, dir, "post.json", tc.post)
			writeReceipt(t, dir, "record.json", tc.record)
			got := readcommon.ReadStoredReceipts(dir, "now")
			if judged := judgedSuffix(&got); judged != tc.judged || got.Broken != tc.broken {
				t.Fatalf("judged %q broken %q, want %q and %q", judged, got.Broken, tc.judged, tc.broken)
			}
		})
	}
}
