package readcommon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storelock"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	reviewDocument  = "review.json"
	codeNoReview    = "missing-review-file"
	earlierRounds   = "x-superseded"
	earlierDirMode  = 0o700
	earlierNameSize = 8
)

// LockBundle keeps a fetch into dir apart from other fetches and from the end
// of a review. The lock lies beside the bundle, since a refused first fetch
// removes the folder itself.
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

// BundleState names what a review of the bundle in dir is about: the commit or
// the uncommitted work, and the diff as it was shown. It is "" without a diff.
func BundleState(dir string) string {
	diff := fileSHA256(dir + bundledDiff)
	if diff == "" {
		return ""
	}
	return OpenBundle(dir).Reviewed() + " " + diff
}

// SetReviewAside moves the review in dir, and the mark that it is unfinished,
// to a folder of their own and returns its name in dir. It returns "" where
// there is none, and while a reviewer may be at work on it.
func SetReviewAside(dir string) (string, error) {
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
	place := filepath.Join(earlierRounds, hex.EncodeToString(name))
	if err := root.MkdirAll(place, earlierDirMode); err != nil {
		return "", jq.Sealed("create "+place, err)
	}
	// The review first: without its mark it would count.
	return place, moveReview(root, "", place, reviewDocument, UnfinishedFile)
}

// PutReviewBack undoes [SetReviewAside], unless a new review was written
// meanwhile.
func PutReviewBack(dir, place string) error {
	root, err := storepath.OpenRoot(dir)
	if err != nil {
		return jq.Sealed("open the bundle", err)
	}
	defer func() { _ = root.Close() }()
	for _, name := range []string{reviewDocument, UnfinishedFile} {
		if _, err := root.Lstat(name); err == nil {
			return nil
		}
	}
	if err := moveReview(root, place, "", UnfinishedFile, reviewDocument); err != nil {
		return err
	}
	_ = root.Remove(place) //nolint:errcheck // an empty folder that stays harms nothing
	return nil
}

func moveReview(root *os.Root, from, to string, names ...string) error {
	for _, name := range names {
		if err := root.Rename(filepath.Join(from, name), filepath.Join(to, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return jq.Sealed("move "+name, err)
		}
	}
	return nil
}

// EarlierReview is the latest review that was set aside in dir, "" without one.
func EarlierReview(dir string) string {
	kept, err := os.ReadDir(filepath.Join(dir, earlierRounds))
	if err != nil {
		return ""
	}
	latest, at := "", time.Time{}
	for _, entry := range kept {
		path := filepath.Join(dir, earlierRounds, entry.Name(), reviewDocument)
		info, err := entry.Info()
		if err == nil && !absent(path) && !info.ModTime().Before(at) {
			latest, at = path, info.ModTime()
		}
	}
	return latest
}

// NameEarlierReview adds to a refusal for a missing review where the one of an
// earlier state is, so that nobody takes it for lost.
func NameEarlierReview(ref *core.RefusalError, root, dir string) *core.RefusalError {
	if earlier := EarlierReview(dir); ref.Code == codeNoReview && earlier != "" {
		ref.Message = core.Msgf("%s; the latest review of an earlier state is kept in %s",
			core.Trusted(ref.Message), DisplayPath(root, earlier))
	}
	return ref
}
