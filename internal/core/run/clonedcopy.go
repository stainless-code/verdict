package run

import (
	"context"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"sync"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
)

const goosDarwin = "darwin"

// cloner is nil where a clone of a folder gains nothing or there is none.
func cloner(goos string) func(from, to string) error {
	if goos == goosDarwin {
		return hostsandbox.CloneDir
	}
	return nil
}

// cloneTree has the system clone the first copy whole. It reads no file by
// that, so each is read once afterwards and compared with what verdict wrote.
// done is false where the folder cannot be cloned, and then nothing is left.
func (v *view) cloneTree(ctx context.Context, src string, sums contenttree.Sums) (done bool, err error) {
	if v.clone(src, v.cwd) != nil {
		if err := contenttree.RemoveTree(v.cwd); err != nil {
			return false, jq.Sealed("clear the clone that failed", err)
		}
		return false, nil
	}
	files, left, err := v.trimClone(src)
	if err != nil {
		return true, err
	}
	if err := v.readClone(ctx, batches(files)); err != nil {
		return true, err
	}
	if !allCopied(sums, v.tree, left) {
		return true, changedSnapshot(src)
	}
	return true, nil
}

// trimClone takes out what this agent may not see, and lists the files by
// folder. The first copy has neither links nor anything else beside files.
func (v *view) trimClone(src string) (files map[string][]walked, left map[string]bool, err error) {
	files, left = map[string][]walked{}, map[string]bool{}
	if err := v.openClone(); err != nil {
		return nil, nil, err
	}
	err = walkRel(v.cwd, func(p, rel string, d fs.DirEntry) error {
		switch {
		case stateOrGit(rel, d.IsDir()), v.leaveOut(v.cwd, rel, rel, v.omits):
			left[rel] = true
			return takeOut(p, d)
		case d.IsDir():
			return nil
		case !d.Type().IsRegular():
			return changedSnapshot(src)
		}
		files[path.Dir(rel)] = append(files[path.Dir(rel)], walked{rel: rel, entry: d})
		return nil
	})
	return files, left, err
}

// openClone lets verdict put its own folders and the bundle into the clone.
func (v *view) openClone() error {
	for _, dir := range []string{v.cwd, v.at(config.VerdictDir)} {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		if err := os.Chmod(dir, viewDirMode); err != nil {
			return jq.Sealed("open "+dir, err)
		}
	}
	return nil
}

func takeOut(p string, d fs.DirEntry) error {
	if err := os.Chmod(filepath.Dir(p), viewDirMode); err != nil {
		return jq.Sealed("open "+filepath.Dir(p), err)
	}
	if err := contenttree.RemoveTree(p); err != nil {
		return err //nolint:wrapcheck // it names the path
	}
	return skipEntry(d)
}

func (v *view) readClone(ctx context.Context, batches [][]walked) error {
	root, err := pinnedDir(v.cwd)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	var mu sync.Mutex
	return atOnce(ctx, comparers(), len(batches), func(i int) error {
		stamps, err := stampsOf(root, batches[i])
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		maps.Copy(v.tree, stamps)
		return nil
	})
}

// stampsOf reads the files of one folder.
func stampsOf(root *os.Root, files []walked) (map[string]stamp, error) {
	folder := path.Dir(files[0].rel)
	dir, err := root.OpenRoot(filepath.FromSlash(folder))
	if err != nil {
		return nil, jq.Sealed(opOpen+folder, err)
	}
	defer func() { _ = dir.Close() }()
	stamps := make(map[string]stamp, len(files))
	for _, f := range files {
		was, err := stampOf(dir, f)
		if err != nil {
			return nil, err
		}
		stamps[f.rel] = was
	}
	return stamps, nil
}

func stampOf(dir *os.Root, f walked) (stamp, error) {
	name := path.Base(f.rel)
	info, held, err := walkedEntry(dir, name, f.entry)
	defer held.Close()
	if err != nil {
		return stamp{}, jq.Sealed("stat "+f.rel, err)
	}
	sum, why := sumPinned(dir, name, info)
	if why != "" {
		return stamp{}, jq.NewErrf("the clone of %s: %s", f.rel, why)
	}
	return stamp{mtime: info.ModTime(), size: info.Size(), mode: info.Mode(), sum: sum}, nil
}
