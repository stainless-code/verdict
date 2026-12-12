package controls

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	shortLen    = 12
	treeFields  = 4
	stderrCap   = 300
	symlinkMode = "120000"
)

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

func readBase(ctx context.Context, cmd core.Commander, repo, root, base string, optional bool) (map[string][]byte, *core.RefusalError) {
	return readPaths(ctx, cmd, repo, root, base, Inventory, true, optional)
}

func readPaths(
	ctx context.Context, cmd core.Commander, repo, root, base string, paths []string, trees, optional bool,
) (map[string][]byte, *core.RefusalError) {
	if !fullSHA.MatchString(base) {
		return nil, refuse(CodeUnavailable, "the bundle does not name a full PR base commit")
	}
	read := append([]string{}, paths...)
	if trees {
		read = append(read, PacksPrefix)
	}
	blobs := &blobReader{cmd: cmd, root: root, base: base, contents: map[string][]byte{}, optional: optional}
	served, ref := blobs.readFixed(ctx, repo, read, paths)
	if ref != nil {
		return nil, ref
	}
	if !trees || served {
		return blobs.contents, nil
	}
	if ref := blobs.readPacks(ctx); ref != nil {
		return nil, ref
	}
	return blobs.contents, nil
}

func lsTree(ctx context.Context, cmd core.Commander, root, base string, recurse bool, paths ...string) (string, error) {
	argv := []string{"ls-tree"}
	if recurse {
		argv = append(argv, "-r")
	}
	argv = append(argv, "-lz", base, "--")
	argv = append(argv, paths...)
	return runGit(ctx, cmd, 0, root, argv...)
}

// ReadPaths reads arbitrary inventory paths at the PR base commit through
// the same D1 seam as the controls snapshot: one `git ls-tree` sizing
// pass, then blob reads, with the contents-API fallback when git cannot
// supply the base. It caps, refuses, and never falls back to the head,
// exactly like the inventory read above; configuration inputs reuse it so
// the trust posture stays in one place.
func ReadPaths(ctx context.Context, cmd core.Commander, repo, root, base string, paths []string) (map[string][]byte, *core.RefusalError) {
	return readPaths(ctx, cmd, repo, root, base, paths, false, false)
}

type blobReader struct {
	contents map[string][]byte
	cmd      core.Commander
	root     string
	base     string
	total    int
	optional bool
}

func (b *blobReader) readFixed(ctx context.Context, repo string, read, paths []string) (bool, *core.RefusalError) {
	if ref := canceledControls(ctx); ref != nil {
		return false, ref
	}
	if b.optional {
		return true, nil
	}
	tree, err := lsTree(ctx, b.cmd, b.root, b.base, false, paths...)
	if err == nil {
		return false, b.read(ctx, tree)
	}
	if ref := canceledControls(ctx); ref != nil {
		return false, ref
	}
	if repo == "" {
		return false, b.unreadable(err)
	}
	contents, ref := readContents(ctx, b.cmd, repo, b.base, read)
	if ref != nil {
		return false, ref
	}
	b.contents = contents
	return true, nil
}

func canceledControls(ctx context.Context) *core.RefusalError {
	if ctx.Err() == nil {
		return nil
	}
	return refuse(CodeCanceled, "canceled before the controls read completed")
}

func (b *blobReader) readPacks(ctx context.Context) *core.RefusalError {
	tree, err := lsTree(ctx, b.cmd, b.root, b.base, true, PacksPrefix)
	if err != nil {
		return b.unreadable(err)
	}
	return b.read(ctx, tree)
}

func (b *blobReader) unreadable(err error) *core.RefusalError {
	return refuse(CodeUnavailable, fmt.Sprintf("PR base %s is not readable here (shallow checkout?): %v", b.base[:shortLen], err))
}

func (b *blobReader) read(ctx context.Context, tree string) *core.RefusalError {
	for entry := range strings.FieldsFuncSeq(tree, func(r rune) bool { return r == 0 }) {
		path, size, ref := parseEntry(entry)
		if ref != nil {
			return ref
		}
		if b.total += size; b.total > MaxTotalBytes {
			return refuse(CodeTooLarge, fmt.Sprintf("controls exceed the %d-byte total cap — trim them at base", MaxTotalBytes))
		}
		body, err := runGit(ctx, b.cmd, size+1, b.root, "show", b.base+":"+path)
		if err != nil {
			return refuse(CodeUnavailable, fmt.Sprintf("could not read %s at %s: %v", path, b.base[:shortLen], err))
		}
		b.contents[path] = []byte(body)
	}
	return nil
}

func parseEntry(entry string) (string, int, *core.RefusalError) {
	meta, path, _ := strings.Cut(entry, "\t")
	fields := strings.Fields(meta)
	if len(fields) != treeFields || fields[1] != "blob" || fields[0] == symlinkMode {
		return "", 0, refuse(CodeUnavailable, fmt.Sprintf("control %s is not a regular file — replace it with one", path))
	}
	size, err := strconv.Atoi(fields[treeFields-1])
	if err != nil || size > MaxFileBytes {
		return "", 0, refuse(CodeTooLarge, fmt.Sprintf("control %s is over the %d-byte cap", path, MaxFileBytes))
	}
	return path, size, nil
}

func runGit(ctx context.Context, cmd core.Commander, outputCap int, root string, args ...string) (string, error) {
	res, err := cmd.Run(ctx, &core.Command{Argv: gitcmd.Argv(root, args...), Env: gitcmd.Env(nil), OutputCap: outputCap})
	if err == nil && res.ExitCode != 0 {
		err = res.ExitFailure("git")
	}
	if err == nil && res.StdoutTruncated {
		err = errors.New("output over its cap")
	}
	if err != nil {
		stderr := strings.TrimSpace(res.Stderr)
		return "", jq.Sealed(stderr[:min(len(stderr), stderrCap)], err)
	}
	return res.Stdout, nil
}
