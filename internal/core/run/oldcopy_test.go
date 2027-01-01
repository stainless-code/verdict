package run

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// This file is the copy as verdict made it before [contenttree.Git.Copy]: a git
// worktree of the content, which git names and checks, and from which whatever
// no agent may see is removed. It is here to be compared with, and nothing else
// runs it.

const ownerBits = 0o700

func (w *workspace) oldTake(ctx context.Context, base string, secrets *withheld) (string, error) {
	dir, _, err := w.git.SnapshotUnder(ctx, base, w.deadline)
	if err != nil {
		return "", jq.Sealed("snapshot the reviewed tree", err)
	}
	if err := w.detach(ctx, dir); err != nil {
		return "", jq.Sealed("detach the snapshot", errors.Join(err, w.git.RemoveCheckout(ctx, dir)))
	}
	if err := w.oldSeal(dir, secrets); err != nil {
		return "", jq.Sealed("seal the snapshot", errors.Join(err, contenttree.RemoveTree(dir)))
	}
	return dir, nil
}

func (w *workspace) oldSeal(dir string, secrets *withheld) error {
	dropped, err := stripLinks(dir)
	if err != nil {
		return err
	}
	w.dropped = dropped
	if w.secrets, err = secrets.removeFrom(dir); err != nil {
		return err
	}
	if w.masked, err = maskProjectConfig(dir); err != nil {
		return err
	}
	if err := readOnly(dir); err != nil {
		return err
	}
	w.print, err = fingerprint(dir)
	return err
}

func stripLinks(dir string) ([]string, error) {
	var links []string
	err := walkRel(dir, func(p, rel string, d fs.DirEntry) error {
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		links = append(links, rel)
		return storepath.Remove(p)
	})
	slices.Sort(links)
	if err != nil {
		return nil, jq.Sealed("drop the snapshot's symlinks", err)
	}
	return links, nil
}

func readOnly(dir string) error {
	dirs := []string{dir}
	err := walkRel(dir, func(p, _ string, d fs.DirEntry) error {
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.Chmod(p, info.Mode().Perm()&ownerBits&^writeBits)
	})
	for i := len(dirs) - 1; i >= 0 && err == nil; i-- {
		err = os.Chmod(dirs[i], readOnlyDirMode)
	}
	if err != nil {
		return jq.Sealed("make the snapshot read-only", err)
	}
	return nil
}

func (w *workspace) detach(ctx context.Context, dir string) error {
	pointer := filepath.Join(dir, gitDir)
	if info, err := os.Lstat(pointer); err != nil || !info.Mode().IsRegular() {
		return jq.NewErrf("%s is not a worktree's .git file", pointer)
	}
	if err := storepath.Remove(pointer); err != nil {
		return jq.Sealed("remove "+pointer, err)
	}
	if err := w.git.Prune(ctx); err != nil {
		return jq.Sealed("prune the snapshot's registration", err)
	}
	return nil
}

// removeFrom takes the files out of the snapshot that every copy is made from.
func (w *withheld) removeFrom(tree string) (maskedConfig, error) {
	var left maskedConfig
	err := walkRel(tree, func(p, rel string, d fs.DirEntry) error {
		pattern, ok := w.covers(rel)
		if d.IsDir() || !ok {
			return nil
		}
		left.add(rel, pattern)
		return storepath.Remove(p)
	})
	if err != nil {
		return maskedConfig{}, jq.Sealed("leave the tree's secret files out", err)
	}
	return left, nil
}

func maskProjectConfig(dir string) (maskedConfig, error) {
	var masked maskedConfig
	patterns := configPatterns(agentcatalog.ProjectConfigPaths())
	err := walkRel(dir, func(p, rel string, d fs.DirEntry) error {
		entry := matchedConfig(dir, strings.Split(rel, slash), patterns)
		if entry == "" {
			return nil
		}
		masked.add(rel, entry)
		if err := storepath.RemoveAll(p); err != nil {
			return err
		}
		return skipEntry(d)
	})
	if err != nil {
		return maskedConfig{}, jq.Sealed("leave the tree's agent configuration out", err)
	}
	return masked.sorted(), nil
}
