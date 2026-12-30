package fetchcore

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/reviewstate"
	"github.com/stainless-code/verdict/internal/storepath"
)

// flagEverySubmodule shows a submodule's new commit whatever its `ignore`
// setting says, so none can be committed under a review that never showed it.
const flagEverySubmodule = "--ignore-submodules=none"

const msgReadAgain = "re-run fetch-local once nothing writes to it"

// uncommitted reports whether the review reads content that no commit holds.
func (m *localMode) uncommitted() bool {
	return m.kind == modeWorktree || m.kind == modeScan || m.kind == modeStaged
}

func captureState(ctx context.Context, r *session, mode *localMode, paths []string) error {
	if !mode.uncommitted() {
		return nil
	}
	state, err := readState(ctx, r, mode, &reviewstate.Selection{Pathspecs: paths, Show: mode.showOnce(ctx, r)})
	mode.state = state
	return err
}

// shownChange is what a reviewer sees of uncommitted work, with its file list.
type shownChange struct {
	err     error
	listed  string
	numstat string
	diff    core.Result
}

// showOnce reads the change the first time the state is read, and nothing when
// the state is read once more to see whether it moved.
func (m *localMode) showOnce(ctx context.Context, r *session) func(env, args []string) error {
	if m.shown != nil || m.kind == modeScan {
		return nil
	}
	return func(env, args []string) error {
		read := func(ctx context.Context, args ...string) (core.Result, error) { return r.runWith(ctx, env, args...) }
		m.shown = &shownChange{}
		m.shown.diff, m.shown.err = read(ctx, slices.Concat([]string{gitCmdDiff, flagEverySubmodule}, args)...)
		if m.shown.err == nil {
			m.shown.listed, m.shown.numstat = fileStats(ctx, read, args)
		}
		return nil
	}
}

// stateUnmoved refuses a checkout that changed while its diff was read: the
// review would show one version and count for another.
func stateUnmoved(ctx context.Context, r *session, mode *localMode, paths []string) error {
	before := mode.state
	if err := captureState(ctx, r, mode, paths); err != nil || before == nil {
		return err
	}
	if !before.Equal(mode.state) {
		return &core.RefusalError{Code: CodeFetchFailed, Message: "the checkout changed while it was read; " + msgReadAgain}
	}
	return nil
}

// commits are the two versions that a review of commits compares.
func (m *localMode) commits(r *session) (base, head string) {
	if r.iso != nil {
		return r.iso.base, r.iso.head
	}
	return m.baseSHA, m.headSHA
}

// requireAllShown stops a fetch whose diff lacks a file that changed. The list
// comes from another call than the diff, and without the selection where the
// review selects everything, so whatever hides a file from one of them is found
// by the other.
func requireAllShown(ctx context.Context, r *session, mode *localMode, paths []string, diff string) error {
	changed, err := changedFiles(ctx, r, mode, paths)
	if err != nil {
		return unreadState(err)
	}
	shown := map[string]bool{}
	_, sections := hunks.Sections(diff)
	for _, section := range sections {
		names := hunks.SectionNames(section)
		shown[names.Old], shown[names.New] = true, true
	}
	for _, path := range changed {
		if !shown[path] {
			return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(
				"%s changed, and the diff does not show it — nothing was fetched, because a review of this diff would "+
					"count for a file nobody read", core.FoldLine(path))}
		}
	}
	return nil
}

func changedFiles(ctx context.Context, r *session, mode *localMode, paths []string) ([]string, error) {
	switch {
	case !mode.uncommitted():
		base, head := mode.commits(r)
		return reviewstate.Git{Cmdr: r.commander, Root: "."}.Listed(ctx, base, head, paths) //nolint:wrapcheck // unreadState words it
	case mode.state == nil, mode.kind == modeScan:
		return nil, nil
	case len(paths) == 0:
		return mode.state.Changed(mode.kind == modeStaged), nil
	}
	return slices.Sorted(maps.Keys(mode.state.Reviewed)), nil
}

func readState(ctx context.Context, r *session, mode *localMode, sel *reviewstate.Selection) (*reviewstate.State, error) {
	git := reviewstate.Git{Cmdr: r.commander, Root: "."}
	base := cmp.Or(mode.baseSHA, mode.emptyTree)
	if base == "" {
		tree, err := git.EmptyTree(ctx)
		if err != nil {
			return nil, unreadState(err)
		}
		base = tree
	}
	if mode.kind == modeStaged {
		sel.Tree = mode.headSHA
	}
	state, err := git.Capture(ctx, base, sel)
	if err != nil {
		return nil, unreadState(err)
	}
	return state, nil
}

func unreadState(err error) error {
	return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not read what the checkout holds: %v", err)}
}

// writeState puts what the review read beside its diff. A scan is read here,
// because the files it shows are known only once the exclusions are out.
func writeState(ctx context.Context, r *session, dir string, mode *localMode) error {
	path := dir + "/" + reviewstate.File
	if !mode.uncommitted() {
		return dropState(path)
	}
	if mode.kind == modeScan {
		if err := captureScan(ctx, r, dir, mode); err != nil {
			return err
		}
	}
	return saveState(r, path, mode)
}

func dropState(path string) error {
	if err := storepath.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not remove %s: %v", path, err)}
	}
	return nil
}

func saveState(r *session, path string, mode *localMode) error {
	raw, err := jq.MarshalIndent(mode.state, "", "  ")
	if err != nil {
		return unreadState(err)
	}
	raw = append(raw, '\n')
	if err := atomic.WriteFile(path, raw); err != nil {
		return unreadState(err)
	}
	sum := sha256.Sum256(raw)
	mode.stateSHA = hex.EncodeToString(sum[:])
	warnUnread(r, mode.state)
	warnFiltered(r, mode.state)
	return nil
}

// warnFiltered names the files a git filter hides. Binary files have a warning
// of their own.
func warnFiltered(r *session, state *reviewstate.State) {
	if len(state.FromDisk) > 0 {
		r.Warn("the diff shows these files as they are on disk, because a git filter commits something else for them: " +
			readcommon.ListPaths(state.FromDisk))
	}
	var hidden []string
	for _, path := range slices.Sorted(maps.Keys(state.Unshown)) {
		if state.Unshown[path] == reviewstate.Filtered {
			hidden = append(hidden, path)
		}
	}
	if len(hidden) > 0 {
		r.Warn("the diff shows only what a git filter commits for these files, not their content " +
			"(binary, too large, or not on disk as staged): " + readcommon.ListPaths(hidden))
	}
}

func captureScan(ctx context.Context, r *session, dir string, mode *localMode) error {
	diff, err := noblock.ReadFile(dir + suffixFullDiff)
	if err != nil {
		return unreadState(err)
	}
	var shown []string
	unshown := reviewstate.Entries{}
	_, sections := hunks.Sections(string(diff))
	for _, section := range sections {
		_, body, _ := strings.Cut(section, newline)
		path := hunks.SectionNames(section).New
		shown = append(shown, path)
		if hunks.Binary(body) {
			unshown[path] = reviewstate.Binary
		}
	}
	if mode.state, err = readState(ctx, r, mode, &reviewstate.Selection{Scan: true, Scanned: shown}); err != nil {
		return err
	}
	mode.state.Unshown = unshown
	if why := readcommon.ScanMoved(contentGit(r).Root, dir); why != "" {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("%s; %s", why, msgReadAgain)}
	}
	return nil
}

func warnUnread(r *session, state *reviewstate.State) {
	unread := state.Unread()
	if len(unread) == 0 {
		return
	}
	more := ""
	if len(unread) > 1 {
		more = fmt.Sprintf(" and %d more", len(unread)-1)
	}
	r.Warn("this review does not read what is staged of " + core.FoldLine(unread[0]) + more +
		" — the gate refuses until that is unstaged, or staged as it was reviewed")
}
