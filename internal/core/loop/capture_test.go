package loopcore

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCaptureLastJudgesChangeNotClocks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		before string
		after  string
		want   string
	}{
		{name: "a fresh record stamped before admission counts", after: `{"est_usd":0.1}`, want: `{"est_usd":0.1}`},
		{name: "an earlier attempt's untouched record is not this one's", before: `{"est_usd":0.1}`},
		{name: "a rewrite with an equal stamp counts", before: `{"est_usd":0.1}`, after: `{"est_usd":0.2}`, want: `{"est_usd":0.2}`},
		{name: "no record at all", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := captureAround(t, tc.before, tc.after); got != tc.want {
				t.Fatalf("record = %q, want %q", got, tc.want)
			}
		})
	}
}

func captureAround(t *testing.T, before, after string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, costFile)
	past := time.Now().Add(-time.Hour)
	stamp := func(body string) {
		if body == "" {
			return
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, past, past); err != nil {
			t.Fatal(err)
		}
	}
	stamp(before)
	attempts := []*attemptCost{{id: "a-1", prior: snapshotCost(dir)}}
	stamp(after)
	captureLast(dir, attempts)
	return string(attempts[0].record)
}
