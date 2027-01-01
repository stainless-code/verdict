package run

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// pack is the content of the first copy in one file. So the first agent can
// have that copy itself, and the next ones are written from here: creating and
// deleting many files is what takes the time.
type pack struct {
	file  *os.File
	files map[string][]packedFile // by folder
	tree  string                  // what it was made from, for a refusal
	dir   string                  // the folder of file, "" where it has no name any more
	dirs  []string
}

type packedFile struct { //nolint:govet // one for each file of the tree, read top down
	rel string
	at  int64
	was stamp
}

// packs is false on macOS, which clones the first copy for each agent.
func packs(goos string) bool { return goos != goosDarwin }

// errNoPack is a pack that could not be written, which is no reason to refuse:
// each agent's copy is made from the first one then.
var errNoPack = jq.NewErr("the first copy could not be packed")

func (w *workspace) packUp(ctx context.Context) error {
	if w.tree == "" || w.writable {
		return nil
	}
	p, err := w.newPack()
	if err == nil {
		err = p.fill(ctx, w.tree, w.sums)
	}
	switch {
	case err == nil:
		w.pack = p
		return nil
	case errors.Is(err, errNoPack):
		return p.close()
	}
	return errors.Join(err, p.close()) //nolint:wrapcheck // both name what they are about
}

// newPack makes the file. Where a file can lose its name while it is open, it
// does, so that nobody else opens it and nothing stays behind.
func (w *workspace) newPack() (*pack, error) {
	p := &pack{tree: w.tree, files: map[string][]packedFile{}}
	var err error
	if p.dir, err = contenttree.NewSnapshotDir(w.git.Root, w.base, w.deadline); err != nil {
		return p, errNoPack
	}
	if p.file, err = os.OpenFile(filepath.Join(p.dir, "pack"), os.O_RDWR|os.O_CREATE|os.O_EXCL, viewFileMode); err != nil {
		return p, errNoPack
	}
	if runtime.GOOS != goosWindows && storepath.RemoveAll(p.dir) == nil {
		p.dir = ""
	}
	return p, nil
}

func (p *pack) close() error {
	if p == nil {
		return nil
	}
	var err error
	if p.file != nil {
		err = p.file.Close()
	}
	if p.dir != "" {
		err = errors.Join(err, contenttree.RemoveTree(p.dir))
	}
	return err //nolint:wrapcheck // the path errors name it
}

// fill reads the first copy, several folders at once, and compares it with what
// verdict wrote.
func (p *pack) fill(ctx context.Context, tree string, sums contenttree.Sums) error {
	found, err := p.layOut(tree)
	if err != nil {
		return err
	}
	root, err := pinnedDir(tree)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	stamps := map[string]stamp{}
	var mu sync.Mutex
	folders := slices.Collect(maps.Keys(found))
	if err := atOnce(ctx, comparers(), len(folders), func(i int) error {
		packed, err := p.take(root, found[folders[i]])
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		p.files[folders[i]] = packed
		for _, f := range packed {
			stamps[f.rel] = f.was
		}
		return nil
	}); err != nil {
		return err
	}
	if !allCopied(sums, stamps, nil) {
		return changedSnapshot(tree)
	}
	return nil
}

type placed struct {
	entry fs.DirEntry
	rel   string
	at    int64
}

// layOut lists the folders and gives each file its place.
func (p *pack) layOut(tree string) (map[string][]placed, error) {
	found, end := map[string][]placed{}, int64(0)
	err := walkRel(tree, func(_, rel string, d fs.DirEntry) error {
		switch {
		case d.IsDir():
			p.dirs = append(p.dirs, rel)
			return nil
		case !d.Type().IsRegular():
			return changedSnapshot(tree)
		}
		info, err := d.Info()
		if err != nil {
			return jq.Sealed("stat "+rel, err)
		}
		dir := path.Dir(rel)
		found[dir] = append(found[dir], placed{rel: rel, entry: d, at: end})
		end += info.Size()
		return nil
	})
	return found, err
}

func (p *pack) take(root *os.Root, files []placed) ([]packedFile, error) {
	dir, err := root.OpenRoot(filepath.FromSlash(path.Dir(files[0].rel)))
	if err != nil {
		return nil, jq.Sealed(opOpen+path.Dir(files[0].rel), err)
	}
	defer func() { _ = dir.Close() }()
	out := make([]packedFile, 0, len(files))
	for _, f := range files {
		was, err := p.takeFile(dir, f)
		if err != nil {
			return nil, err
		}
		out = append(out, packedFile{rel: f.rel, at: f.at, was: was})
	}
	return out, nil
}

func (p *pack) takeFile(dir *os.Root, f placed) (stamp, error) {
	name := path.Base(f.rel)
	info, held, err := walkedEntry(dir, name, f.entry)
	defer held.Close()
	if err != nil {
		return stamp{}, jq.Sealed("stat "+f.rel, err)
	}
	in, _, why := openPinned(dir, name, info)
	if why != "" {
		return stamp{}, jq.NewErrf("%s in the first copy: %s", f.rel, why)
	}
	defer func() { _ = in.Close() }()
	to, sum := &packWriter{to: io.NewOffsetWriter(p.file, f.at)}, sha256.New()
	// No more than its size, or it would run into the next one's place. A file of
	// another size has another sum.
	_, err = io.Copy(io.MultiWriter(to, sum), io.LimitReader(in, info.Size()))
	switch {
	case to.failed:
		return stamp{}, errNoPack
	case err != nil:
		return stamp{}, jq.Sealed("read "+f.rel, err)
	}
	was := stamp{mtime: info.ModTime(), size: info.Size(), mode: info.Mode()}
	sum.Sum(was.sum[:0])
	return was, nil
}

// packWriter tells a pack that cannot be written from a copy that cannot be
// read.
type packWriter struct {
	to     io.Writer
	failed bool
}

func (w *packWriter) Write(chunk []byte) (int, error) {
	n, err := w.to.Write(chunk)
	w.failed = w.failed || err != nil
	return n, err //nolint:wrapcheck // takeFile looks at failed
}

// handOver moves the first copy to where this agent works, and is false if
// another one has it or it cannot be moved. It is offered once: one that had to
// stay is for close to delete, and every copy comes from the pack.
func (w *workspace) handOver(ctx context.Context, to string) bool {
	w.mu.Lock()
	first := w.tree
	offered := w.offered
	w.offered = true
	w.mu.Unlock()
	if first == "" || offered || w.moved(ctx, first, to) != nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tree = ""
	return true
}

// moved renames a folder. Its own ".." changes by that, so it has to be
// writable. On Windows that has to wait while another program, a virus scanner
// for one, has a file in it open.
func (w *workspace) moved(ctx context.Context, from, to string) error {
	if err := os.Chmod(from, viewDirMode); err != nil {
		return err //nolint:wrapcheck // the caller makes the copy another way
	}
	rename := w.rename
	if rename == nil {
		rename = os.Rename
	}
	err := rename(from, to)
	for pause := firstMovePause; atomic.Transient(err) && pause <= longestMovePause && ctx.Err() == nil; pause *= 2 {
		time.Sleep(pause)
		err = rename(from, to)
	}
	return err
}

// The pauses are 1.5 s together. To write a copy of a big repository from the
// pack takes longer.
const (
	firstMovePause   = 50 * time.Millisecond
	longestMovePause = 800 * time.Millisecond
)

// fromPack gives this agent the first copy itself if nobody has it yet, and
// otherwise one written from the pack.
func (v *view) fromPack(ctx context.Context) error {
	if !v.first(ctx, v.cwd) {
		return v.unpack(ctx)
	}
	files, left, err := v.trimClone(v.pack.tree)
	if err != nil {
		return err
	}
	if err := v.readClone(ctx, batches(files)); err != nil {
		return err
	}
	return v.asPacked(left)
}

// asPacked is an error if a file is not as it was packed, is gone, or was never
// packed.
func (v *view) asPacked(left map[string]bool) error {
	unseen := maps.Clone(v.tree)
	for _, f := range slices.Concat(slices.Collect(maps.Values(v.pack.files))...) {
		if got, ok := v.tree[f.rel]; ok && got.like(&f.was) {
			delete(unseen, f.rel)
		} else if ok || !leftOutAbove(f.rel, left) {
			return changedSnapshot(v.pack.tree)
		}
	}
	if len(unseen) > 0 {
		return changedSnapshot(v.pack.tree)
	}
	return nil
}

func (s *stamp) like(was *stamp) bool {
	return s.sum == was.sum && s.size == was.size && s.mode == was.mode && s.mtime.Equal(was.mtime)
}

func (v *view) unpack(ctx context.Context) error {
	for _, dir := range append([]string{here}, v.pack.dirs...) {
		if err := storepath.Mkdir(v.at(dir), viewDirMode); err != nil {
			return jq.Sealed(opCreate+v.at(dir), err)
		}
	}
	folders := slices.Collect(maps.Values(v.pack.files))
	var mu sync.Mutex
	if err := atOnce(ctx, copiers(runtime.GOOS), len(folders), func(i int) error {
		stamps, err := v.unpackFolder(folders[i])
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		maps.Copy(v.tree, stamps)
		return nil
	}); err != nil {
		return err
	}
	_, left, err := v.trimClone(v.pack.tree)
	maps.DeleteFunc(v.tree, func(rel string, _ stamp) bool { return leftOutAbove(rel, left) })
	return err
}

func (v *view) unpackFolder(files []packedFile) (map[string]stamp, error) {
	stamps := make(map[string]stamp, len(files))
	for _, f := range files {
		dst := v.at(f.rel)
		sum, err := writeCopy(dst, io.NewSectionReader(v.pack.file, f.at, f.was.size), f.was.mode.Perm(), f.was.mtime)
		if err != nil {
			return nil, err
		}
		if sum != f.was.sum {
			return nil, changedSnapshot(v.pack.tree)
		}
		now, err := os.Lstat(dst)
		if err != nil {
			return nil, jq.Sealed("stat "+dst, err)
		}
		was := f.was
		was.mode = now.Mode()
		stamps[f.rel] = was
	}
	return stamps, nil
}
