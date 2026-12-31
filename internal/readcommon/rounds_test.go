package readcommon

import (
	"os"
	"path/filepath"
	"testing"
)

func writeRound(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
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

func TestAReviewGoesAsideAndBack(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if place := setAside(t, dir); place != "" || EarlierReview(dir) != "" {
		t.Fatalf("an empty bundle has a review in %q", place)
	}
	writeRound(t, dir, reviewDocument, "one")
	if err := WriteUnfinished(dir, &Unfinished{Agent: "claude", Code: "agent-failed"}); err != nil {
		t.Fatal(err)
	}
	place := setAside(t, dir)
	if got := readRound(t, EarlierReview(dir)); place == "" || got != "one" || ReviewUnfinished(dir) != nil {
		t.Fatalf("set aside to %q: %q, mark %v", place, got, ReviewUnfinished(dir))
	}
	if err := PutReviewBack(dir, place); err != nil {
		t.Fatal(err)
	}
	if readRound(t, filepath.Join(dir, reviewDocument)) != "one" || ReviewUnfinished(dir) == nil || EarlierReview(dir) != "" {
		t.Error("the review and its mark are not back")
	}
}

func TestANewerReviewIsNotOverwritten(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeRound(t, dir, reviewDocument, "one")
	place := setAside(t, dir)
	writeRound(t, dir, reviewDocument, "two")
	if err := PutReviewBack(dir, place); err != nil {
		t.Fatal(err)
	}
	if readRound(t, filepath.Join(dir, reviewDocument)) != "two" || readRound(t, EarlierReview(dir)) != "one" {
		t.Error("one of the two reviews is lost")
	}
}

func TestAReviewAtWorkStaysWhereItIs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeRound(t, dir, reviewDocument, "one")
	if err := WriteUnfinished(dir, &Unfinished{Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	if place := setAside(t, dir); place != "" {
		t.Errorf("the review of a running reviewer went to %q", place)
	}
}
