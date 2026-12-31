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

func setAside(t *testing.T, dir, state string) string {
	t.Helper()
	place, err := SetReviewAside(dir, state)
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

func bringBack(t *testing.T, dir, state string) {
	t.Helper()
	if _, err := BringReviewBack(dir, state); err != nil {
		t.Fatal(err)
	}
}

func TestAReviewComesBackWithItsState(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if place := setAside(t, dir, "a"); place != "" {
		t.Fatalf("an empty bundle has a review in %q", place)
	}
	writeRound(t, dir, "one")
	if err := WriteUnfinished(dir, &Unfinished{Agent: "claude", Code: "agent-failed"}); err != nil {
		t.Fatal(err)
	}
	setAside(t, dir, "a")
	writeRound(t, dir, "two")
	setAside(t, dir, "b")
	bringBack(t, dir, "c")
	requireRound(t, dir, "missing", "two", false)
	bringBack(t, dir, "a") // the older one, and with its mark
	requireRound(t, dir, "one", "two", true)
	bringBack(t, dir, "b") // the bundle has a review
	requireRound(t, dir, "one", "two", true)
}

// What was written into a bundle in parts is about no state, and none brings it
// back.
func TestAReviewOfNoStateStaysAway(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeRound(t, dir, "one")
	setAside(t, dir, "")
	bringBack(t, dir, "")
	requireRound(t, dir, "missing", "one", false)
}

func TestABundleInPartsHasNoState(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "full.diff"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	whole := BundleState(dir)
	if err := BeginFetch(dir); err != nil {
		t.Fatal(err)
	}
	if state, ref := BundleState(dir), FetchUnfinished("", dir); whole == "" || state != "" || ref == nil || !FetchChangedNothing(dir, whole) {
		t.Errorf("whole %q, in parts %q, refusal %v", whole, state, ref)
	}
	if err := EndFetch(dir); err != nil || BundleState(dir) != whole || FetchUnfinished("", dir) != nil {
		t.Errorf("not whole again: %v", err)
	}
}

func TestAReviewAtWorkStaysWhereItIs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeRound(t, dir, "one")
	if err := WriteUnfinished(dir, &Unfinished{Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	if place := setAside(t, dir, "a"); place != "" {
		t.Errorf("the review of a running reviewer went to %q", place)
	}
}

func TestAReviewThatARunRetiredIsNotOfAnEarlierState(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	place := filepath.Join(dir, EarlierRounds, "retired")
	if err := os.MkdirAll(place, 0o700); err != nil {
		t.Fatal(err)
	}
	writeRound(t, place, "one")
	if earlier := EarlierReview(dir); earlier != "" {
		t.Errorf("%s is called the review of an earlier state, and nothing says of which", earlier)
	}
}
