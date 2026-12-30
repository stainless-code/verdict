package fetchcore

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/stainless-code/verdict/internal/contenttree"
)

const modeWorktree = "worktree"

func nameWorktree(ctx context.Context, r *session, mode *localMode) {
	if mode.kind != modeWorktree || r.throwaway {
		return
	}
	tree, err := contentGit(r).Worktree(ctx)
	if err != nil {
		r.Warn(fmt.Sprintf("could not name the reviewed content (%v) — source.json records no content_tree, "+
			"so no VERIFIED claim can land on this bundle", err))
		return
	}
	mode.contentTree = tree
}

func (m *localMode) contentRefs() []string {
	if m.kind != modeWorktree || m.contentTree == "" {
		return nil
	}
	return []string{isolationBase(m), m.contentTree}
}

func captureContentTree(ctx context.Context, r *session, mode *localMode) {
	switch {
	case mode.kind == modeWorktree, r.throwaway:
		return
	case mode.kind == modeStaged:
		r.Warn("a --staged bundle reviews the index, which verdict verify does not run — source.json records " +
			"no content_tree, so no VERIFIED claim can land on this bundle; fetch-local without --staged to verify fixes")
		return
	}
	tree, err := contentGit(r).Commit(ctx, mode.headSHA)
	if err != nil {
		r.Warn(fmt.Sprintf("could not name the reviewed content (%v) — source.json records no content_tree, "+
			"so no VERIFIED claim can land on this bundle", err))
		return
	}
	mode.contentTree = tree
}

func contentGit(r *session) contenttree.Git {
	root := r.repoRoot
	if root == "" {
		root = "."
	}
	return contenttree.Git{Cmdr: r.commander, Root: root, Env: envList(r.env)}
}

func envList(env map[string]string) []string {
	if env == nil {
		return nil
	}
	out := make([]string, 0, len(env))
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out = append(out, k+"="+env[k])
	}
	return out
}
