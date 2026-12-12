package initcore

import (
	"context"
	"os"
	"path/filepath"
	"slices"

	"github.com/stainless-code/verdict/internal/contenttree"
)

const (
	nodeModules = "node_modules"
	venv        = ".venv"
)

var shareProposals = []struct{ lockfile, dir string }{
	{"package-lock.json", nodeModules},
	{"pnpm-lock.yaml", nodeModules},
	{"yarn.lock", nodeModules},
	{"uv.lock", venv},
	{"poetry.lock", venv},
}

func proposedShares(ctx context.Context, g contenttree.Git) []string {
	var dirs []string
	for _, p := range shareProposals {
		info, err := os.Lstat(filepath.Join(g.Root, p.lockfile))
		if err != nil || !info.Mode().IsRegular() || slices.Contains(dirs, p.dir) {
			continue
		}
		if acceptedShare(ctx, g, p.dir) {
			dirs = append(dirs, p.dir)
		}
	}
	return dirs
}

func acceptedShare(ctx context.Context, g contenttree.Git, dir string) bool {
	ignored, err := g.Ignored(ctx, dir+"/")
	if err != nil || !ignored {
		return false
	}
	tracked, err := g.Tracked(ctx, dir)
	return err == nil && !tracked
}
