package readcommon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/gitcmd"
)

// CheckLocalFresh refuses dirty bundles whose tracked working tree
// has changed.
func CheckLocalFresh(ctx context.Context, runner core.Commander, root, dir string) *core.RefusalError {
	source := dir + "/source.json"
	if JSONStr(source, "kind") != "worktree" || JSONRaw(source, "dirty") != strconv.FormatBool(true) {
		return nil
	}
	if JSONStr(source, "head_sha") != "" {
		return nil
	}
	if localDiffMatches(ctx, runner, root, JSONStr(source, "worktree_diff_sha256")) {
		return nil
	}
	return &core.RefusalError{
		Code:    "coverage-stale",
		Message: "dirty working tree no longer matches the fetched review; re-run fetch-local",
	}
}

func localDiffMatches(ctx context.Context, runner core.Commander, root, expected string) bool {
	if runner == nil || expected == "" {
		return false
	}
	// The same hook-free worktree diff fetch-local hashed (against HEAD, or the
	// empty tree on an unborn repo): no external diff or
	// textconv driver, clean and process filters on so a file reads as git sees
	// it.
	result, ok := gitOut(ctx, runner, root, nil, "diff", "HEAD")
	if !ok {
		// A repository with no commit was read against the empty tree instead.
		tree, unborn := emptyTreeIfUnborn(ctx, runner, root)
		if !unborn {
			return false
		}
		if result, ok = gitOut(ctx, runner, root, nil, "diff", tree); !ok {
			return false
		}
	}
	sum := sha256.Sum256([]byte(result.Stdout))
	return hex.EncodeToString(sum[:]) == expected
}

// emptyTreeIfUnborn names the empty tree of the repository's object format when
// HEAD resolves to nothing: `rev-parse --verify -q` exits 1 for a missing ref
// alone, so a failure of any other kind never reads as an unborn branch.
func emptyTreeIfUnborn(ctx context.Context, runner core.Commander, root string) (string, bool) {
	head, err := runner.Run(ctx, &core.Command{
		Argv: gitcmd.Argv(root, "rev-parse", "--verify", "-q", "HEAD"), Env: gitcmd.Env(nil),
	})
	if err != nil || head.ExitCode != 1 || strings.TrimSpace(head.Stdout) != "" {
		return "", false
	}
	tree, ok := gitOut(ctx, runner, root, strings.NewReader(""), "hash-object", "-t", "tree", "--stdin")
	id := strings.TrimSpace(tree.Stdout)
	return id, ok && id != ""
}

// gitOut runs git hook-free and reports its complete answer.
func gitOut(ctx context.Context, runner core.Commander, root string, stdin io.Reader, args ...string) (core.Result, bool) {
	result, err := runner.Run(ctx, &core.Command{Argv: gitcmd.Argv(root, args...), Env: gitcmd.Env(nil), Stdin: stdin})
	return result, err == nil && result.ExitCode == 0 && !result.StdoutTruncated
}
