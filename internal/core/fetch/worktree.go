package fetchcore

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storepath"
)

type isolation struct {
	dir  string
	base string
	head string
}

func setupIsolation(ctx context.Context, s *session, slug string, mode *localMode, stage string) (*isolation, bool, error) {
	target, skip, ref := isolationTarget(ctx, s, mode)
	if ref != nil {
		return nil, false, ref
	}
	if skip {
		return nil, false, nil
	}
	dir, ref := resolveIsolationDir(s.repoRoot, slug, stage)
	if ref != nil {
		return nil, false, ref
	}
	if err := addIsolation(ctx, s, dir, target); err != nil {
		return nil, false, err
	}
	return &isolation{dir: dir, base: isolationBase(mode), head: target}, true, nil
}

func addIsolation(ctx context.Context, s *session, dir, target string) error {
	opts, err := checkoutOptions(ctx, s)
	if mt, ok := errors.AsType[*core.MissingToolError](err); ok {
		return mt
	}
	if err != nil {
		return &core.RefusalError{
			Code:    codeWorktreeFailed,
			Message: core.Msgf("could not read the filter configuration an isolated worktree must switch off: %v", err),
		}
	}
	res, err := s.run(ctx, slices.Concat(opts, []string{gitCmdWorktree, gitWorktreeAdd, flagDetach, dir, target})...)
	if mt, ok := errors.AsType[*core.MissingToolError](err); ok {
		return mt
	}
	if err != nil {
		scrubIsolation(ctx, s, dir)
		return &core.RefusalError{
			Code: codeWorktreeFailed,
			Message: core.Msgf("could not check out isolated worktree at %s: %s",
				readcommon.ShortSHA(strings.TrimSpace(target)), headBytes(res.Stderr, numExcerpt)),
		}
	}
	return nil
}

// git exits 1 when no filter driver is configured.
func checkoutOptions(ctx context.Context, s *session) ([]string, error) {
	res, err := s.run(ctx, gitcmd.ListFilters...)
	if err != nil && (res.ExitCode != 1 || res.Stdout != "") {
		return nil, err
	}
	return gitcmd.FilterOptions(res.Stdout), nil
}

func isolationBase(mode *localMode) string {
	return cmp.Or(mode.baseSHA, mode.emptyTree)
}

func scrubIsolation(ctx context.Context, s *session, dir string) {
	ctx = context.WithoutCancel(ctx)
	if _, err := s.run(ctx, gitCmdWorktree, gitWorktreeRemove, flagForce, dir); err != nil {
		s.Warn(fmt.Sprintf("isolated worktree %s was not scrubbed after a failed checkout (%v)", dir, err))
	}
	_ = storepath.RemoveAll(dir)
}

func isolationTarget(ctx context.Context, s *session, mode *localMode) (string, bool, error) {
	switch mode.kind {
	case modeStash, modeRange, modeBranch:
		return committedTarget(mode)
	case modeStaged:
		return stagedTarget(ctx, s, mode)
	default:
		return dirtyTarget(ctx, s)
	}
}

func committedTarget(mode *localMode) (string, bool, error) {
	if mode.headSHA == "" {
		return "", false, &core.RefusalError{
			Code:    codeWorktreeFailed,
			Message: "could not check out isolated worktree: the review target has no head commit",
		}
	}
	return mode.headSHA, false, nil
}

func stagedTarget(ctx context.Context, s *session, mode *localMode) (string, bool, error) {
	args := []string{gitCmdCommitTree, mode.headSHA}
	if mode.baseSHA != "" {
		args = append(args, "-p", mode.baseSHA)
	}
	args = append(args, "-m", msgWorktreeCommit)
	head, err := s.gitLine(ctx, args...)
	if err != nil {
		if mt, ok := errors.AsType[*core.MissingToolError](err); ok {
			return "", false, mt
		}
		return "", false, &core.RefusalError{
			Code:    codeWorktreeFailed,
			Message: core.Msgf("could not materialize the staged tree for an isolated worktree: %s", head),
		}
	}
	if head == "" {
		return "", false, &core.RefusalError{
			Code:    codeWorktreeFailed,
			Message: "could not materialize the staged tree for an isolated worktree: empty commit id",
		}
	}
	return head, false, nil
}

// git stash create prints nothing on a clean tree.
func dirtyTarget(ctx context.Context, s *session) (string, bool, error) {
	target := s.gitLineOrEmpty(ctx, gitCmdStash, gitStashCreate)
	if target == "" {
		return "", true, nil
	}
	return target, false, nil
}

func resolveIsolationDir(root, slug, stage string) (string, error) {
	state := stage
	if state == "" {
		state = readcommon.StateDir(root)
	}
	if err := storepath.MkdirAll(state, dirPerm); err != nil {
		return "", &core.RefusalError{
			Code:    codeWorktreeFailed,
			Message: core.Msgf("could not create %s for an isolated worktree: %v", state, err),
		}
	}
	dir := filepath.ToSlash(filepath.Join(state, ".worktree-"+slug))
	for i := 2; ; i++ {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			return dir, nil
		}
		if i > numWorktreeSuffixes {
			return "", &core.RefusalError{
				Code:    codeWorktreeFailed,
				Message: core.Msgf("could not reserve an isolated worktree path under %s (too many stale checkouts)", state),
			}
		}
		dir = fmt.Sprintf("%s/.worktree-%s-%d", state, slug, i)
	}
}

func (iso *isolation) cleanup(ctx context.Context, s *session) {
	if iso == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	if _, err := s.run(ctx, gitCmdWorktree, gitWorktreeRemove, flagForce, iso.dir); err != nil {
		s.Warn(fmt.Sprintf("isolated worktree %s was not removed (%v) — remove it with: git worktree remove --force %s",
			iso.dir, err, iso.dir))
		return
	}
	_ = storepath.RemoveAll(iso.dir)
}

func (s *session) git(ctx context.Context, args ...string) (core.Result, error) {
	if s.iso != nil {
		return s.runIn(ctx, s.iso.dir, args...)
	}
	return s.run(ctx, args...)
}
