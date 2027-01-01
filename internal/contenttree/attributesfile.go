package contenttree

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/stainless-code/verdict/internal/jq"
)

const keyAttributesFile = "core.attributesFile"

// attributesFor is the file that a relative core.attributesFile names in the
// checkout, "" where git finds the right one by itself. Git looks for it from
// the top of its working tree, which is the copy when it reads the copy. One
// that is tracked is there as well. What a name that leaves the tree finds
// beside the copy is somebody else's.
func (g Git) attributesFor(ctx context.Context, dest string) (string, error) {
	res, err := g.exec(ctx, "config", flagZ, "--type=path", "--get", keyAttributesFile)
	if err != nil {
		return "", err
	}
	if res.ExitCode > 1 {
		return "", jq.NewErrf("git config %s exited %d: %s", keyAttributesFile, res.ExitCode, reason(res))
	}
	file, _, _ := strings.Cut(res.Stdout, nul)
	if file == "" || filepath.IsAbs(file) || strings.HasPrefix(file, "/") {
		return "", nil
	}
	if info, err := os.Lstat(filepath.Join(dest, file)); filepath.IsLocal(file) && err == nil && info.Mode().IsRegular() {
		return "", nil
	}
	g, err = g.absolute()
	return filepath.Join(g.Root, file), err
}
