package run

import (
	"context"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// folderBatch is how many files of one folder one goroutine takes at a time.
const folderBatch = 256

// copyTree gives one agent its copy: the first one itself, one from the pack, a
// clone, and otherwise one made file by file, several folders at once.
func (v *view) copyTree(ctx context.Context, src string, sums contenttree.Sums) error {
	v.tree = map[string]stamp{}
	if done, err := v.copyWhole(ctx, src, sums); done || err != nil {
		return err
	}
	if err := storepath.Mkdir(v.cwd, viewDirMode); err != nil {
		return jq.Sealed(opCreate+v.cwd, err)
	}
	if src == "" {
		return nil
	}
	return v.copyEach(ctx, src, sums)
}

// copyWhole needs no look at each file of the first copy.
func (v *view) copyWhole(ctx context.Context, src string, sums contenttree.Sums) (done bool, err error) {
	switch {
	case v.pack != nil:
		return true, v.fromPack(ctx)
	case src != "" && v.clone != nil && !v.writable:
		return v.cloneTree(ctx, src, sums)
	}
	return false, nil
}

func (v *view) copyEach(ctx context.Context, src string, sums contenttree.Sums) error {
	files, left, err := v.copyFolders(src)
	if err != nil {
		return err
	}
	if err := v.copyFiles(ctx, src, batches(files)); err != nil {
		return err
	}
	if !allCopied(sums, v.tree, left) {
		return changedSnapshot(src)
	}
	return nil
}

// copyFolders makes every folder before a file is put into one, and lists the
// files by folder. left is what this copy leaves out.
func (v *view) copyFolders(src string) (files map[string][]walked, left map[string]bool, err error) {
	files, left = map[string][]walked{}, map[string]bool{}
	err = walkRel(src, func(p, rel string, d fs.DirEntry) error {
		switch {
		case stateOrGit(rel, d.IsDir()), v.leaveOut(src, rel, rel, v.omits):
			left[rel] = true
			return skipEntry(d)
		case d.Type()&fs.ModeSymlink != 0:
			v.dropped = append(v.dropped, rel)
			return nil
		case d.IsDir():
			return new(copier).entry(p, v.at(rel), rel, d)
		}
		files[path.Dir(rel)] = append(files[path.Dir(rel)], walked{rel: rel, entry: d})
		return nil
	})
	return files, left, err
}

func (v *view) at(rel string) string { return filepath.Join(v.cwd, filepath.FromSlash(rel)) }

func batches(files map[string][]walked) [][]walked {
	var out [][]walked
	for _, folder := range files {
		for len(folder) > folderBatch {
			out, folder = append(out, folder[:folderBatch]), folder[folderBatch:]
		}
		out = append(out, folder)
	}
	return out
}

func (v *view) copyFiles(ctx context.Context, src string, batches [][]walked) error {
	var mu sync.Mutex
	return atOnce(ctx, copiers(runtime.GOOS), len(batches), func(i int) error {
		to := copier{stamps: map[string]stamp{}, shut: !v.writable}
		for _, f := range batches[i] {
			if err := to.entry(filepath.Join(src, filepath.FromSlash(f.rel)), v.at(f.rel), f.rel, f.entry); err != nil {
				return err
			}
		}
		mu.Lock()
		defer mu.Unlock()
		maps.Copy(v.tree, to.stamps)
		return nil
	})
}

// copiers is how many folders are written at once. Windows is slower with more
// than one.
func copiers(goos string) int {
	if goos == goosWindows {
		return 1
	}
	return comparers()
}

func comparers() int { return min(runtime.GOMAXPROCS(0), maxComparers) }

// atOnce does the jobs with n goroutines and stops at the first error.
func atOnce(ctx context.Context, n, jobs int, do func(int) error) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(n, jobs) {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < jobs && ctx.Err() == nil; i = int(next.Add(1)) - 1 {
				stopAt(stop, do(i))
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx) //nolint:wrapcheck // the first error of do, or the caller's own deadline
}

func stopAt(stop context.CancelCauseFunc, err error) {
	if err != nil {
		stop(err)
	}
}
