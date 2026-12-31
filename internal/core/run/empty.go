package run

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	"github.com/stainless-code/verdict/internal/exclude"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/shellquote"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	reasonSecret    = "secret-builtin"
	excludedNamed   = 3
	excludedPosted  = 20
	maxEmptyBundled = 16 << 20
)

// reviewOfNothing writes the review of a change that leaves nothing to look
// at, without starting an agent. It is nil whenever there is anything an agent
// could judge. What it writes says that nothing was reviewed, so that nobody
// takes it for a change that was read and found good.
func (st *state) reviewOfNothing(dir string) (*core.RunResponse, *core.RefusalError) {
	if !st.req.ReviewEmpty || st.req.Print || st.req.Resume || !leavesNothing(dir) {
		return nil, nil
	}
	excluded, _ := excludedPaths(dir)
	summary, message := "Nothing was reviewed: the change is empty.", "the diff is empty, so no agent was started"
	if len(excluded) > 0 {
		summary = "Nothing was reviewed: every changed file is excluded from review: " + namedFiles(excluded, excludedPosted, "`") + "."
		message = "every changed file is excluded from review: " + namedFiles(excluded, excludedNamed, "") +
			". No agent was started. " + includeAgain(excluded)
	} else if note := readcommon.UntrackedNote(dir); note != "" {
		message += ". " + note + " (git add puts a new file into the diff)"
	}
	if ref := st.writeReviewOfNothing(dir, summary); ref != nil {
		return nil, ref
	}
	st.warn(core.Msgf("nothing was reviewed: %s", message))
	return &core.RunResponse{
		Repo: st.req.Repo, Pr: st.req.Pr, At: core.NowUTC(st.now()),
		Data: &core.RunData{
			Agent: st.req.Agent, Argv: []string{}, Bundle: st.display(dir), Artifact: st.display(dir + "/" + reviewFile),
			Fresh: true, Budget: st.budget,
		},
		Next: st.next(dir),
	}, nil
}

// reviewWithoutAgent claims nothing: its lists are there and empty.
type reviewWithoutAgent struct { //nolint:govet // published key order
	SchemaVersion string `json:"schema_version"`
	Summary       string `json:"summary"`
	Findings      [0]any `json:"findings"`
	Receipts      [0]any `json:"receipts"`
	Coverage      [0]any `json:"coverage"`
}

func (st *state) writeReviewOfNothing(dir, summary string) *core.RefusalError {
	if ref := st.refuseLinkedPaths(&launchTarget{evidence: dir, output: dir, artifact: reviewFile}); ref != nil {
		return ref
	}
	raw, err := jq.MarshalIndent(reviewWithoutAgent{SchemaVersion: "1", Summary: summary}, "", "  ")
	if err == nil {
		// An earlier launch record would name an agent as the author.
		err = storepath.Remove(dir + "/" + launcherFile)
	}
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		err = atomic.WriteFile(dir+"/"+reviewFile, append(raw, '\n'))
	}
	if err != nil {
		return st.refuse(codeRecordFailed, fmt.Sprintf("cannot write the review of an empty change: %v", err))
	}
	return nil
}

// leavesNothing is true of a bundle that holds no line to read and nothing
// else to judge: no spec or context, no evidence of an extension, no finding
// that is still open, no execution that was begun.
func leavesNothing(dir string) bool {
	return emptyFile(dir+"/full.diff") && nothingUnaccounted(dir) && !contextInBundle(dir) &&
		absent(dir+"/extension-evidence.json") && noOpenFinding(dir) && !panelcore.CheckExecution(dir, nil).Active
}

func emptyFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() == 0
}

func absent(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// nothingUnaccounted holds an empty diff to the raw one it was cut from: what
// the raw one has must be in the list of excluded files.
func nothingUnaccounted(dir string) bool {
	raw := dir + "/full.raw.diff"
	if absent(raw) || emptyFile(raw) {
		return true
	}
	excluded, ok := excludedPaths(dir)
	return ok && len(excluded) > 0
}

func noOpenFinding(dir string) bool {
	path := dir + "/findings.json"
	if absent(path) {
		return true
	}
	var entries []struct {
		Status string `json:"status"`
	}
	if !readBundled(path, &entries) {
		return false
	}
	for _, entry := range entries {
		if entry.Status == "" || entry.Status == readcommon.StatusOpen {
			return false
		}
	}
	return true
}

func excludedPaths(dir string) ([]core.ExcludedPath, bool) {
	var receipt core.ExcludedFile
	ok := readBundled(dir+"/excluded.json", &receipt)
	return receipt.Excluded, ok
}

func readBundled(path string, into any) bool {
	raw, err := readcommon.ReadConfined(path, maxEmptyBundled)
	return err == nil && json.Unmarshal(raw, into) == nil
}

func namedFiles(files []core.ExcludedPath, limit int, quote string) string {
	named := make([]string, 0, limit)
	for i := range files[:min(len(files), limit)] {
		path := core.FoldLine(files[i].Path)
		if quote != "" {
			path = quote + strings.ReplaceAll(path, quote, "'") + quote
		}
		named = append(named, fmt.Sprintf("%s (%s)", path, files[i].RuleID))
	}
	list := strings.Join(named, ", ")
	if more := len(files) - limit; more > 0 {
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
