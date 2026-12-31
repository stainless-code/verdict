package readcommon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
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

// Verdict can be killed after any step of a move. A review never lies anywhere
// without its mark then, and the next fetch finds it.
func TestAnInterruptedMoveLosesNeitherReviewNorMark(t *testing.T) {
	t.Parallel()
	for _, back := range []bool{false, true} {
		for done := range 3 {
			t.Run(fmt.Sprintf("back %v, killed after step %d", back, done), func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				interrupt(t, dir, back, done)
				requireMarked(t, dir)
				setAside(t, dir, "a")
				bringBack(t, dir, "a")
				requireRound(t, dir, "draft", "missing", true)
			})
		}
	}
}

func interrupt(t *testing.T, dir string, back bool, done int) {
	t.Helper()
	const place = EarlierRounds + "/a1"
	mark := &Unfinished{Agent: "claude", Code: "agent-failed"}
	move := &reviewMove{mark: mark, dir: dir, to: place}
	if back {
		move.from, move.to = place, ""
	}
	if err := os.MkdirAll(filepath.Join(dir, place), 0o700); err != nil {
		t.Fatal(err)
	}
	writeRound(t, filepath.Join(dir, move.from), "draft")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	move.root = root
	err = errors.Join(WriteUnfinished(filepath.Join(dir, move.from), mark),
		os.WriteFile(filepath.Join(dir, place, earlierState), []byte("a"), 0o600))
	for _, step := range move.steps()[:done] {
		err = errors.Join(err, step())
	}
	if err != nil {
		t.Fatal(err)
	}
}

func requireMarked(t *testing.T, dir string) {
	t.Helper()
	for _, place := range []string{dir, filepath.Join(dir, EarlierRounds, "a1")} {
		if !absent(filepath.Join(place, reviewDocument)) && ReviewUnfinished(place) == nil {
			t.Errorf("the draft in %s has no mark", place)
		}
	}
}

func TestADraftStaysOneWhenItsReviewerEndsDuringTheRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mark := &Unfinished{Agent: "claude"}
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	begin := func() { must(WriteUnfinished(dir, mark)) }
	end := func() { must(ClearUnfinished(dir)) }
	begin()
	if UnfinishedAround(dir, end) == nil {
		t.Error("the reviewer ended during the read, and its draft counts")
	}
	if UnfinishedAround(dir, begin) == nil {
		t.Error("the reviewer began during the read, and its draft counts")
	}
	end()
	if UnfinishedAround(dir, func() {}) != nil {
		t.Error("a finished review does not count")
	}
}

// lateCancel is canceled right after its first look, as when Ctrl+C comes while
// the lock is being taken.
type lateCancel struct {
	context.Context //nolint:containedctx // a context of its own kind

	looks atomic.Int32
}

func (c *lateCancel) Err() error {
	if c.looks.Add(1) == 1 {
		return nil
	}
	return context.Canceled
}

func TestALockThatWasTakenIsReleasedAfterACancel(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "7")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	release, ref := HoldBundle(&lateCancel{Context: t.Context()}, "", dir)
	if ref == nil {
		release()
	}
	again, err := LockBundle(t.Context(), dir, 0)
	if err != nil {
		t.Fatalf("the lock is lost until the program ends: %v", err)
	}
	again()
}
