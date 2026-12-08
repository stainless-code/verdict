package verifycore

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// minHeadLen is the shortest head sha the graded commit is looked up by.
const minHeadLen = 7

// GradedTree reads the tree id of the content a bundle grades: the tree
// fetch-local captured for a local bundle, the head commit's tree otherwise.
// gap names why it is unknown. err is set only when ctx ended, which stops
// the run instead of reading as a gap.
func GradedTree(ctx context.Context, cmdr core.Commander, root, dir string, local bool, head string,
) (tree, gap string, err error) {
	if local {
		if tree := readcommon.JSONStr(filepath.Join(dir, "source.json"), "content_tree"); tree != "" {
			return tree, "", nil
		}
		return "", "the bundle records no content tree — re-run fetch-local; its warning names why", nil
	}
	if cmdr == nil || len(head) < minHeadLen {
		return "", "the graded head is unknown, so its content tree cannot be read", nil
	}
	tree, readErr := contenttree.Git{Cmdr: cmdr, Root: root}.Commit(ctx, head)
	if ctx.Err() != nil {
		return "", "canceled", ctx.Err()
	}
	return tree, commitGap(head, readErr), nil
}

// BundleGradedTree is [GradedTree] for a caller that holds only the bundle
// directory.
func BundleGradedTree(ctx context.Context, cmdr core.Commander, root, dir string) (tree, gap string, err error) {
	local := readcommon.IsLocalBundleDir(dir) || readcommon.IsCorpusBundleDir(dir)
	return GradedTree(ctx, cmdr, root, dir, local, readcommon.OpenBundle(dir).Head())
}

// commitGap names why the graded commit's tree is unknown ("" when it is
// known).
func commitGap(head string, err error) string {
	switch {
	case errors.Is(err, contenttree.ErrUnresolved):
		return "the graded commit " + readcommon.ShortSHA(head) + " is not in the local repository — fetch it to compare content"
	case err != nil:
		return "the graded commit's content tree could not be read: " + err.Error()
	}
	return ""
}
