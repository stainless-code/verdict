package run

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/exclude"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/shellquote"
)

const (
	codeNothingToReview = "nothing-to-review"
	reasonSecret        = "secret-builtin"
	excludedShown       = 3
	maxExcludedRead     = 16 << 20
)

// refuseEmpty stops a local review whose diff is empty before an agent is
// started for it. Only a caller that asked for it is stopped: a loop over a
// clean tree and a pull request of excluded files end green today.
func (st *state) refuseEmpty(dir string) *core.RefusalError {
	if !st.req.RefuseEmpty || st.req.Print || !readcommon.IsLocalBundleDir(dir) || !emptyDiff(dir) {
		return nil
	}
	if excluded := excludedPaths(dir); len(excluded) > 0 {
		return &core.RefusalError{Code: codeNothingToReview, Message: core.Msgf(
			"every changed file is excluded from review: %s, so no agent was started. %s", namedFiles(excluded), includeAgain(excluded))}
	}
	message := "the diff of this review is empty, so no agent was started"
	if note := readcommon.UntrackedNote(dir); note != "" {
		message += ". " + note + " (git add puts a new file into the diff)"
	}
	return st.refuse(codeNothingToReview, message)
}

// emptyDiff is false for a diff that is missing: the launch says so itself.
func emptyDiff(dir string) bool {
	info, err := os.Stat(dir + "/full.diff")
	return err == nil && info.Size() == 0
}

func excludedPaths(dir string) []core.ExcludedPath {
	raw, err := readcommon.ReadConfined(dir+"/excluded.json", maxExcludedRead)
	if err != nil {
		return nil
	}
	var receipt core.ExcludedFile
	if json.Unmarshal(raw, &receipt) != nil {
		return nil
	}
	return receipt.Excluded
}

func namedFiles(files []core.ExcludedPath) string {
	named := make([]string, 0, excludedShown)
	for i := range files[:min(len(files), excludedShown)] {
		named = append(named, fmt.Sprintf("%s (%s)", files[i].Path, files[i].RuleID))
	}
	list := strings.Join(named, ", ")
	if more := len(files) - excludedShown; more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	return list
}

// includeAgain names the flag that brings the first file back that can come
// back. A secret path never does.
func includeAgain(files []core.ExcludedPath) string {
	for i := range files {
		if files[i].Reason != reasonSecret {
			return "To review one anyway, fetch again with --ignore " + shellquote.Arg("!"+exclude.LiteralPath(files[i].Path))
		}
	}
	return "A file that can hold a secret is never reviewed"
}
