package readcommon

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// UnfinishedFile lies beside a review.json that is not a review yet. `run`
// writes it before the agent starts and removes it when the agent has ended
// well, so it is still there when a reviewer failed, ran out of time or was
// killed, and when verdict itself was.
const UnfinishedFile = "review.unfinished.json"

// CodeReviewUnfinished refuses what a reviewer left that did not finish.
const CodeReviewUnfinished = "review-unfinished"

const maxUnfinishedBytes = 1 << 20

// Unfinished says who began the review and, once that is known, how it ended.
type Unfinished struct {
	SchemaVersion string `json:"schema_version"`
	Agent         string `json:"agent"`
	StartedAt     string `json:"started_at"`
	EndedAt       string `json:"ended_at,omitempty"`
	Code          string `json:"code,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// ReviewUnfinished is nil when nothing says that the review in dir is
// unfinished. A bundle whose review was written without `run` has no such file.
// One that cannot be read still says it.
func ReviewUnfinished(dir string) *Unfinished {
	path := filepath.Join(dir, UnfinishedFile)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	found := &Unfinished{}
	raw, err := readMark(dir)
	if err != nil || json.Unmarshal(raw, found) != nil {
		return &Unfinished{Code: CodeReviewUnfinished, Reason: UnfinishedFile + " cannot be read"}
	}
	return found
}

// UnfinishedAround reads the review of the bundle in dir with read, and returns
// the mark that lay beside it before or after. A run marks the review before
// its agent writes and can end during the read, so one look alone could take
// its draft for a review.
func UnfinishedAround(dir string, read func()) *Unfinished {
	before := ReviewUnfinished(dir)
	read()
	return cmp.Or(ReviewUnfinished(dir), before)
}

// readMark follows a link on the way to the bundle and none inside it.
func readMark(dir string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, jq.Sealed("open the bundle", err)
	}
	defer func() { _ = root.Close() }()
	file, err := OpenRegularNoSymlinkIn(root, UnfinishedFile)
	if err != nil {
		return nil, jq.Sealed("open "+UnfinishedFile, err)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, maxUnfinishedBytes))
	if err != nil {
		return nil, jq.Sealed("read "+UnfinishedFile, err)
	}
	return raw, nil
}

// Running is true while nobody has seen the reviewer end: it is at work, or
// verdict was killed with it.
func (u *Unfinished) Running() bool { return u.Code == "" }

// Why says in one line why the review does not count.
func (u *Unfinished) Why() string {
	if u.Running() {
		return core.Msgf("%s began at %s and has not finished: it is still running, or it was killed", u.Agent, u.StartedAt)
	}
	return core.Msgf("%s", u.Reason)
}

// Refusal is what every verb answers that would take the review for one.
func (u *Unfinished) Refusal(root, dir string) *core.RefusalError {
	return &core.RefusalError{Code: CodeReviewUnfinished, ReviewRunning: u.Running(), Message: core.Msgf(
		"the reviewer did not finish: %s. Whatever it left in %s is kept for reading and does not count as a review",
		u.Why(), DisplayPath(root, filepath.Join(dir, "review.json")))}
}

// WriteUnfinished keeps u beside the review in dir.
func WriteUnfinished(dir string, u *Unfinished) error {
	u.SchemaVersion = "1"
	raw, err := jq.MarshalIndent(u, "", "  ")
	if err == nil {
		err = atomic.WriteFile(filepath.Join(dir, UnfinishedFile), append(raw, '\n'))
	}
	if err != nil {
		return jq.Sealed("write "+UnfinishedFile, err)
	}
	return nil
}

// ClearUnfinished lets the review in dir count.
func ClearUnfinished(dir string) error {
	if err := storepath.Remove(filepath.Join(dir, UnfinishedFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return jq.Sealed("remove "+UnfinishedFile, err)
	}
	return nil
}
