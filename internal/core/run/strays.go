package run

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
)

const maxComparers = 8

type walked struct {
	entry fs.DirEntry
	rel   string
}

func (v *view) treeStrays(root *os.Root, out *settled) {
	seen, byDir := map[string]bool{}, map[string][]walked{}
	//nolint:errcheck // best effort: a write the walk cannot read is still discarded
	_ = walkRel(v.cwd, func(_, rel string, d fs.DirEntry) error {
		switch {
		case rel == v.rel, rel == gitDir:
			return filepath.SkipDir
		case d.IsDir():
			return nil
		}
		seen[rel] = true
		dir := path.Dir(rel)
		byDir[dir] = append(byDir[dir], walked{rel: rel, entry: d})
		return nil
	})
	out.strays = append(out.strays, v.changedIn(root, byDir)...)
	for rel := range v.tree {
		if !seen[rel] {
			out.strays = append(out.strays, rel)
		}
	}
}

func (v *view) changedIn(root *os.Root, byDir map[string][]walked) []string {
	var strays []string
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, min(runtime.GOMAXPROCS(0), maxComparers))
	for dir, files := range byDir {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			changed := v.changedFiles(root, dir, files)
			mu.Lock()
			defer mu.Unlock()
			strays = append(strays, changed...)
		})
	}
	wg.Wait()
	return strays
}

// changedFiles compares the files of one folder. Without a way in, all of them
// count as changed.
func (v *view) changedFiles(root *os.Root, dir string, files []walked) []string {
	if root == nil {
		return namesOf(files)
	}
	at, err := root.OpenRoot(filepath.FromSlash(dir))
	if err != nil {
		return namesOf(files)
	}
	defer func() { _ = at.Close() }()
	return namesOf(slices.DeleteFunc(files, func(f walked) bool { return !v.treeChanged(at, f) }))
}

func namesOf(files []walked) []string {
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.rel
	}
	return names
}

func (v *view) treeChanged(dir *os.Root, f walked) bool {
	name := path.Base(f.rel)
	info, held, err := walkedEntry(dir, name, f.entry)
	defer held.Close()
	want, ok := v.tree[f.rel]
	return !ok || err != nil || want.differs(dir, name, info)
}
