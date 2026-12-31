package readcommon

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storelock"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	reviewDocument  = "review.json"
	codeNoReview    = "missing-review-file"
	earlierState    = "state"
	fetchUnfinished = ".fetch.unfinished"
	earlierDirMode  = 0o700
	earlierNameSize = 8
	stateBytes      = 4 << 10
)

// EarlierRounds is the folder of a bundle that keeps the reviews of its
// earlier states.
const EarlierRounds = "x-superseded"

// LockBundle keeps a fetch into dir apart from other fetches, and from what
// reads the review and the change as one: record, post and the end of a review.
// The lock lies beside the bundle, since a refused first fetch removes the
// folder itself.
func LockBundle(ctx context.Context, dir string, wait time.Duration) (func(), error) {
	return lockBeside(ctx, dir, "fetch-", wait)
}

// LockReview keeps two reviews of one bundle apart: they write the same file,
// and the first to end would let the other's draft count.
func LockReview(ctx context.Context, dir string, wait time.Duration) (func(), error) {
	return lockBeside(ctx, dir, "review-", wait)
}

func lockBeside(ctx context.Context, dir, what string, wait time.Duration) (func(), error) {
	unlock, err := storelock.AcquireContext(ctx, filepath.Join(filepath.Dir(dir), what+filepath.Base(dir)), wait)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller asks which of the lock's errors it is
	}
	return unlock, nil
}

// HoldBundle takes the bundle in dir for a verb that reads its review and its
// change, and refuses one that a fetch left in parts. A folder that is not
// there is the verb's own refusal.
func HoldBundle(ctx context.Context, root, dir string) (release func(), ref *core.RefusalError) {
	if !IsDir(dir) {
		return func() {}, nil
	}
	release, err := LockBundle(ctx, dir, storelock.DefaultWait)
	switch {
	case errors.Is(err, storelock.ErrBusy):
		return nil, BundleBusy(root, dir)
	case err != nil && ctx.Err() != nil:
		return nil, &core.RefusalError{Code: "canceled", Message: "canceled while waiting for a fetch of this bundle"}
	case err != nil:
		return nil, &core.RefusalError{Code: "record-failed", Message: core.Msgf("could not lock %s: %v", DisplayPath(root, dir), err)}
	}
	if ref := FetchUnfinished(root, dir); ref != nil {
		release()
		return nil, ref
	}
	return release, nil
}

// BundleBusy is the refusal of whoever waited in vain for the bundle's lock.
func BundleBusy(root, dir string) *core.RefusalError {
	return &core.RefusalError{Code: "store-busy", Message: core.Msgf(
		"a fetch, record or post is at work on %s: wait until it has ended", DisplayPath(root, dir))}
}

// BeginFetch marks the bundle as one that holds parts of two states.
func BeginFetch(dir string) error {
	if err := atomic.WriteFile(filepath.Join(dir, fetchUnfinished), nil); err != nil {
		return jq.Sealed("write "+fetchUnfinished, err)
	}
	return nil
}

// EndFetch says that the bundle is whole again.
func EndFetch(dir string) error {
	if err := storepath.Remove(filepath.Join(dir, fetchUnfinished)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return jq.Sealed("remove "+fetchUnfinished, err)
	}
	return nil
}

// FetchUnfinished refuses a bundle whose latest fetch was killed or refused
// after it had begun to write: its head and its diff may be of two states.
func FetchUnfinished(root, dir string) *core.RefusalError {
	if absent(filepath.Join(dir, fetchUnfinished)) {
		return nil
	}
	return &core.RefusalError{Code: "missing-bundle", Message: core.Msgf("a fetch into %s is still running or broke off, so the bundle "+
		"may hold parts of two states: wait until it has ended, or fetch it again", DisplayPath(root, dir))}
}

// BundleState names what a review of the bundle in dir is about: the commit or
// the uncommitted work, and the diff as it was shown. It is "" where nothing
// says so: without a diff, and after a fetch that did not finish.
func BundleState(dir string) string {
	if !absent(filepath.Join(dir, fetchUnfinished)) {
		return ""
	}
	return headAndDiff(dir)
}

func headAndDiff(dir string) string {
	diff := fileSHA256(dir + bundledDiff)
	if diff == "" {
		return ""
	}
	return OpenBundle(dir).Reviewed() + " " + diff
}

// FetchChangedNothing reports whether a fetch that is not finished left the
// bundle's head and diff as they were in state.
func FetchChangedNothing(dir, state string) bool { return state != "" && headAndDiff(dir) == state }

// SetReviewAside moves the review in dir, and the mark that it is unfinished,
// to a folder of their own, together with the state it was written for, and
// returns the folder's name in dir. It returns "" where there is no review, and
// while a reviewer may be at work on it.
func SetReviewAside(dir, state string) (string, error) {
	mark := ReviewUnfinished(dir)
	if mark != nil && mark.Running() || mark == nil && absent(filepath.Join(dir, reviewDocument)) {
		return "", nil
	}
	root, err := storepath.OpenRoot(dir)
	if err != nil {
		return "", jq.Sealed("open the bundle", err)
	}
	defer func() { _ = root.Close() }()
	name := make([]byte, earlierNameSize)
	_, _ = rand.Read(name) // crypto/rand never fails
	place := filepath.Join(EarlierRounds, hex.EncodeToString(name))
	if err := root.MkdirAll(place, earlierDirMode); err != nil {
		return "", jq.Sealed("create "+place, err)
	}
	if err := atomic.WriteFile(filepath.Join(dir, place, earlierState), []byte(state)); err != nil {
		return "", jq.Sealed("keep the state of the review", err)
	}
	return place, (&reviewMove{root: root, mark: mark, dir: dir, to: place}).run()
}

// BringReviewBack returns the latest review that was written for state to a
// bundle that has none, and the folder it was in, "" without one.
func BringReviewBack(dir, state string) (string, error) {
	if state == "" || !absent(filepath.Join(dir, reviewDocument)) || !absent(filepath.Join(dir, UnfinishedFile)) {
		return "", nil
	}
	place := roundOf(dir, state)
	if place == "" {
		return "", nil
	}
	root, err := storepath.OpenRoot(dir)
	if err != nil {
		return "", jq.Sealed("open the bundle", err)
	}
	defer func() { _ = root.Close() }()
	if err := (&reviewMove{root: root, mark: ReviewUnfinished(filepath.Join(dir, place)), dir: dir, from: place}).run(); err != nil {
		return "", err
	}
	_ = root.RemoveAll(place) //nolint:errcheck // a folder that stays holds no review
	return place, nil
}

// roundOf is the latest folder that holds a review of state. One with a mark
// alone comes after those: a move that was interrupted leaves such a folder.
func roundOf(dir, state string) string {
	of := func(name string) string {
		return latestRound(dir, func(place string) bool {
			kept, err := jq.CappedFile(filepath.Join(dir, place, earlierState), stateBytes)
			return err == nil && string(kept) == state && !absent(filepath.Join(dir, place, name))
		})
	}
	return cmp.Or(of(reviewDocument), of(UnfinishedFile))
}

// reviewMove moves a review between two folders of the bundle in dir. Verdict
// can be killed after any step, and a review without its mark would count, so
// the mark is in both places while the review moves.
type reviewMove struct {
	root          *os.Root
	mark          *Unfinished
	dir, from, to string
}

func (m *reviewMove) run() error {
	for _, step := range m.steps() {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

func (m *reviewMove) steps() []func() error {
	review := func() error {
		err := m.root.Rename(filepath.Join(m.from, reviewDocument), filepath.Join(m.to, reviewDocument))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return jq.Sealed("move "+reviewDocument, err)
		}
		return nil
	}
	if m.mark == nil {
		return []func() error{review}
	}
	return []func() error{
		func() error { return WriteUnfinished(filepath.Join(m.dir, m.to), m.mark) },
		review,
		func() error { return ClearUnfinished(filepath.Join(m.dir, m.from)) },
	}
}

// latestRound is the newest folder of a set-aside review that fits.
func latestRound(dir string, fits func(place string) bool) string {
	kept, err := os.ReadDir(filepath.Join(dir, EarlierRounds))
	if err != nil {
		return ""
	}
	latest, at := "", time.Time{}
	for _, entry := range kept {
		place := filepath.Join(EarlierRounds, entry.Name())
		info, err := entry.Info()
		if err == nil && fits(place) && !info.ModTime().Before(at) {
			latest, at = place, info.ModTime()
		}
	}
	return latest
}

// EarlierReview is the latest review that a fetch set aside in dir, "" without
// one. What a run retired to the same folder carries no state.
func EarlierReview(dir string) string {
	place := latestRound(dir, func(place string) bool {
		return !absent(filepath.Join(dir, place, reviewDocument)) && !absent(filepath.Join(dir, place, earlierState))
	})
	if place == "" {
		return ""
	}
	return filepath.Join(dir, place, reviewDocument)
}

// NameEarlierReview adds to a refusal for a missing review where the one of an
// earlier state is, so that nobody takes it for lost, or for the one to use.
func NameEarlierReview(ref *core.RefusalError, root, dir string) *core.RefusalError {
	if earlier := EarlierReview(dir); ref.Code == codeNoReview && earlier != "" {
		ref.Message = core.Msgf("%s; the latest review of an earlier state is kept in %s and does not count for this one",
			core.Trusted(ref.Message), DisplayPath(root, earlier))
	}
	return ref
}
