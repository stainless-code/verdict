package readcommon

import (
	"os"
	"path/filepath"
	"testing"
)

func writeRound(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, reviewDocument), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readRound(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return "missing"
	}
	return string(raw)
}

func setAside(t *testing.T, dir string) string {
	t.Helper()
	place, err := SetReviewAside(dir)
	if err != nil {
		t.Fatal(err)
	}
	return place
}

func requireRound(t *testing.T, dir, review, earlier string, marked bool) {
	t.Helper()
	got, was, mark := readRound(t, filepath.Join(dir, reviewDocument)), readRound(t, EarlierReview(dir)), ReviewUnfinished(dir) != nil
	if got != review || was != earlier || mark != marked {
		t.Fatalf("review %q, earlier %q, marked %v; want %q, %q, %v", got, was, mark, review, earlier, marked)
	}
}

func TestAReviewGoesAsideAndBack(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if place := setAside(t, dir); place != "" {
		t.Fatalf("an empty bundle has a review in %q", place)
	}
	writeRound(t, dir, "one")
	if err := WriteUnfinished(dir, &Unfinished{Agent: "claude", Code: "agent-failed"}); err != nil {
		t.Fatal(err)
	}
	place := setAside(t, dir)
	requireRound(t, dir, "missing", "one", false)
	if err := PutReviewBack(dir, place); err != nil {
		t.Fatal(err)
	}
	requireRound(t, dir, "one", "missing", true)
}

func TestANewerReviewIsNotOverwritten(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeRound(t, dir, "one")
	place := setAside(t, dir)
	writeRound(t, dir, "two")
	if err := PutReviewBack(dir, place); err != nil {
		t.Fatal(err)
	}
	requireRound(t, dir, "two", "one", false)
}

func TestAReviewAtWorkStaysWhereItIs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeRound(t, dir, "one")
	if err := WriteUnfinished(dir, &Unfinished{Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	if place := setAside(t, dir); place != "" {
		t.Errorf("the review of a running reviewer went to %q", place)
	}
}
