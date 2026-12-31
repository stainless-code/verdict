package readcommon

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	maxExcludedBytes = 16 << 20
	pullRequestFile  = "/PR.json"
)

// NothingUntold is the note about a bundle whose diff is empty for a reason
// that nobody can read any more.
const NothingUntold = "whether anything was reviewed cannot be told: the diff is empty, and the list of excluded files cannot be read"

// NothingReviewedNote says in a few words that the bundle in dir holds nothing
// a review could have looked at, "" when it holds something. What says yes to
// such a bundle must say this too: no agent and no person read anything.
func NothingReviewedNote(dir string) string {
	excluded, nothing := NothingToReview(dir)
	switch {
	case nothing && len(excluded) > 0:
		return "nothing was reviewed: every changed file is excluded from review"
	case nothing:
		return "nothing was reviewed: the change is empty"
	case holdsNoLine(dir) && !accounted(dir):
		return NothingUntold
	}
	return ""
}

// NothingToReview is true of a bundle that holds no line to read, and no spec,
// context or evidence of an extension to judge. Every file of the change is
// then in excluded.
func NothingToReview(dir string) (excluded []core.ExcludedPath, nothing bool) {
	if !holdsNoLine(dir) || !accounted(dir) {
		return nil, false
	}
	excluded, _ = excludedOf(dir)
	return excluded, listsOnly(dir, excluded)
}

func holdsNoLine(dir string) bool {
	return emptyRegular(dir+bundledDiff) && !contextOf(dir) && absent(dir+"/extension-evidence.json")
}

// accounted holds an empty diff to the raw one it was cut from: what the raw
// one has must be in the list of excluded files.
func accounted(dir string) bool {
	excluded, ok := excludedOf(dir)
	raw := dir + "/full.raw.diff"
	return ok && (len(excluded) > 0 || absent(raw) || emptyRegular(raw))
}

func emptyRegular(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() == 0
}

func absent(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

func contextOf(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "context.txt"))
	return err == nil && info.Mode().IsRegular()
}

func excludedOf(dir string) ([]core.ExcludedPath, bool) {
	path := dir + "/excluded.json"
	if absent(path) {
		return nil, true
	}
	raw, err := ReadConfined(path, maxExcludedBytes)
	if err != nil {
		return nil, false
	}
	var receipt core.ExcludedFile
	err = json.Unmarshal(raw, &receipt)
	return receipt.Excluded, err == nil
}

// listsOnly holds the diff to what the host lists: a file that is neither in
// the diff nor excluded was not sent.
func listsOnly(dir string, excluded []core.ExcludedPath) bool {
	path := dir + pullRequestFile
	if absent(path) {
		return true
	}
	files, ok := jsonFieldAt(path, "files")
	known := map[string]bool{}
	for i := range excluded {
		known[excluded[i].Path] = true
	}
	for _, file := range jq.Elements(files) {
		entry, _ := jq.AsMap(file)
		ok = ok && known[jq.StrOf(entry["path"])]
	}
	return ok
}
