package indexcore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
)

const (
	impactHeadRef         = "HEAD"
	impactCanceled        = "canceled"
	impactCanceledMessage = "canceled before index completed"
)

const (
	impactNoIndex    = "impact wants an index: --index <ref|dir>"
	impactNotAStore  = "impact: %s carries no index store (no %s directory)"
	impactStoreTrees = "trees"
	impactHeadStale  = "» impact: the index answers for tree %s, the bundle head is %s; impact rows describe the named index"
	impactUnresolved = "» impact: the bundle head %s is not in this clone; impact rows describe %s, not the reviewed head"
)

// ImpactRequest is one impact hand-off: the diff a bundle carries, the index
// the operator named, and the per-list row cap.
type ImpactRequest struct { //nolint:govet // field grouping documents the request surface
	core.ReadRequest
	// Index is the named hand-off: a revision resolvable in the reviewed
	// repository, or a directory holding an index store.
	Index string
	// Diff is the bundle's unified diff, the only change input.
	Diff string
	// Head is the bundle's head commit, when it read one. It never selects a
	// tree: it decides whether the named index is stale.
	Head string
	// Limit caps each published list ([DefaultLimit] when zero).
	Limit    int `max:"200" min:"1"`
	Warnings []string
}

// Impact is the hand-off answer: the blast-radius data profile, the index the
// rows came from, and the warnings the resolution raised.
type Impact struct {
	Data     *Data
	Index    string
	Warnings []string
}

// ImpactOf computes the blast radius a fetched bundle hands off to a review:
// the changed declarations of Diff, their callers to the depth cap, and the
// candidate tests, against the index the operator named.
//
// A named index that is absent, unresolvable, or corrupt refuses typed; an
// index that answers for a tree other than the bundle head warns and proceeds,
// because the operator asked for that index and the rows still describe it.
func ImpactOf(ctx context.Context, req *ImpactRequest) (*Impact, *core.RefusalError) {
	st := &state{req: &Request{ReadRequest: req.ReadRequest, Warnings: req.Warnings}}
	if err := ctx.Err(); err != nil {
		return nil, &core.RefusalError{Code: impactCanceled, Message: impactCanceledMessage}
	}
	if strings.TrimSpace(req.Index) == "" {
		return nil, &core.RefusalError{Code: codeBadFlags, Message: impactNoIndex}
	}
	root, store, at, from, ref := impactStore(req.Index, st.sourceRoot())
	if ref != nil {
		return nil, ref
	}
	st.trust = st.readTrust(ctx, root)
	tree, commit, ref := st.queryRefAt(ctx, root, at)
	if ref != nil {
		return nil, ref
	}
	t, ref := readTree(store, treeRef{tree: tree, at: at, from: from})
	if ref != nil {
		return nil, ref
	}
	headTree, headKnown := st.impactHead(ctx, root, req.Head)
	stale := st.impactStale(tree, req.Head, headTree, headKnown)
	changes := blastChanges(req.Diff)
	pkgs := packageMap(t)
	symbols := blastSymbols(pkgs, t, changes)
	callers, unresolved := blastCallers(pkgs, t, blastRoots(symbols))
	tests, depthTruncated := blastTests(t, symbols)
	blast := &Blast{
		Input:   BlastInput{Head: req.Head, Paths: changedPaths(changes)},
		Indexed: true, Symbols: symbolRows(symbols), Callers: callers,
		Tests: tests, unresolved: unresolved, DepthTruncated: depthTruncated,
	}
	limit := req.Limit
	if limit == 0 {
		limit = DefaultLimit
	}
	data := impactData(t, tree, commit, stale, blast, limit)
	return &Impact{Data: data, Index: impactSource(tree), Warnings: st.warnings}, nil
}

func impactSource(tree string) string { return "index:" + tree }

func impactStore(index, sourceRoot string) (root, store, at, from string, ref *core.RefusalError) {
	info, err := os.Stat(index)
	if errors.Is(err, os.ErrNotExist) {
		root = sourceRoot
		return root, storePath(root), index, "", nil
	}
	if err != nil {
		return "", "", "", "", &core.RefusalError{
			Code: codeIndexFailed, Message: core.Msgf("impact: cannot read --index %s: %s", index, err.Error()),
		}
	}
	if !info.IsDir() {
		root = sourceRoot
		return root, storePath(root), index, "", nil
	}
	dir, absErr := filepath.Abs(index)
	if absErr != nil {
		return "", "", "", "", &core.RefusalError{
			Code: codeIndexFailed, Message: core.Msgf("impact: --index %s is not addressable: %s", index, absErr.Error()),
		}
	}
	store = storePath(dir)
	if !isDir(filepath.Join(store, impactStoreTrees)) {
		return "", "", "", "", &core.RefusalError{
			Code:    codeBadFlags,
			Message: core.Msgf(impactNotAStore, dir, config.VerdictDir+"/"+storeDirName),
		}
	}
	return dir, store, impactHeadRef, dir, nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (st *state) impactHead(ctx context.Context, root, head string) (string, bool) {
	if !shaRe.MatchString(head) {
		return "", false
	}
	tree, ref := st.resolveTree(ctx, root, head)
	if ref != nil {
		return "", false
	}
	return tree, true
}

func (st *state) impactStale(tree, head, headTree string, headKnown bool) bool {
	switch {
	case head == "":
		return false
	case !headKnown:
		st.warn(core.Msgf(impactUnresolved, head, tree))
	case headTree != tree:
		st.warn(core.Msgf(impactHeadStale, tree, headTree))
	default:
		return false
	}
	return true
}

func changedPaths(changes []blastChange) []string {
	out := make([]string, 0, len(changes))
	for _, ch := range changes {
		if !slices.Contains(out, ch.path) {
			out = append(out, ch.path)
		}
	}
	return out
}

func impactData(t *treeIndex, tree, commit string, stale bool, blast *Blast, limit int) *Data {
	blast.Counts = blastCounts(blast, t)
	blast.Truncated = blastTruncated(blast, limit)
	cov := coverageOf(t)
	return &Data{
		Kind: QueryBlastRadius, Tree: tree, Commit: commit, Stale: stale,
		Limit: limit, Blast: blast, Files: cov.files, Skipped: cov.skipped,
	}
}
