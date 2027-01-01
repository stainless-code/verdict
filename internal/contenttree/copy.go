package contenttree

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// Kind is what a path of the content is on disk.
type Kind int

const (
	// Regular is a regular file.
	Regular Kind = iota
	// Link is a symbolic link, which a copy never holds.
	Link
	// Module is a submodule, of which a copy holds an empty directory.
	Module

	absent
)

// File is one path of the content, in slash form.
type File struct {
	Path string
	Kind Kind
}

// modes are those of what a copy makes.
type modes struct{ dir, file, exec os.FileMode }

var (
	readOnly = modes{dir: 0o500, file: 0o400, exec: 0o500}
	writable = modes{dir: dirPerm, file: filePerm, exec: execPerm}
)

// Copy writes the checkout's content into dest, an empty directory, read-only
// and in the form that a commit of it holds, as [Git.Snapshot] does. It names
// no tree, so it reads each file once and adds nothing to the repository but
// the blobs of files whose form git changes.
//
// take is asked for each path, one at a time, before any file is opened. What
// it does not take is neither opened nor written, whatever dest is later used
// for. A link is asked for too, and left out either way.
//
// Every directory on the way to a file is one of the checkout: a link in its
// place refuses the copy if a file is found behind it, whenever it appears.
func (g Git) Copy(ctx context.Context, dest string, take func(File) bool) (Sums, error) {
	g, err := g.absolute()
	if err != nil {
		return nil, err
	}
	entries, kept, err := g.list(ctx)
	if err != nil {
		return nil, err
	}
	c := copying{git: g, dest: dest, index: entries, modes: readOnly}
	if c.files, err = c.look(ctx, entries); err != nil {
		return nil, err
	}
	for _, e := range kept {
		c.files = append(c.files, found{entry: e, exec: e.mode == execMode, stored: true})
	}
	c.files = slices.DeleteFunc(c.files, func(f found) bool {
		return !take(File{Path: f.path, Kind: f.kind}) || f.kind == Link
	})
	if err := c.run(ctx); err != nil {
		return nil, err
	}
	return c.sums(), nil
}

// Sums has the SHA-256 of each file of a copy, by its path in the index. A disk
// that ignores case or normal form can spell that path differently.
type Sums map[string][sha256.Size]byte

func (c *copying) sums() Sums {
	all := make(Sums, len(c.files))
	for i := range c.files {
		if f := &c.files[i]; f.written {
			all[f.path] = f.sum
		}
	}
	return all
}

// found is a path of the content as the first look at the disk saw it.
type found struct {
	entry

	now     string // the mode git gives the file on disk
	kind    Kind
	sum     [sha256.Size]byte
	exec    bool
	stored  bool // its content is the index's, whatever the disk has
	written bool
}

func (m modes) of(f *found) os.FileMode {
	if f.exec {
		return m.exec
	}
	return m.file
}

type copying struct {
	attrs map[string]pathAttrs
	read  func() // runs after each reading of a file, in tests
	git   Git
	dest  string
	index []entry
	files []found

	convert []*found
	modes   modes
	mu      sync.Mutex
}

func (c *copying) run(ctx context.Context) error {
	if err := c.nameable(runtime.GOOS); err != nil {
		return err
	}
	paths := make([]string, len(c.files))
	for i := range c.files {
		paths[i] = c.files[i].path
	}
	var err error
	if c.attrs, err = c.git.attributes(ctx, paths); err != nil {
		return err
	}
	dirs, err := c.makeDirs()
	if err != nil {
		return err
	}
	return c.fill(ctx, dirs)
}

func (c *copying) fill(ctx context.Context, dirs []string) error {
	if err := c.inDirs(ctx, writers(runtime.GOOS), c.files, c.copyFiles); err != nil {
		return err
	}
	if err := c.fromGit(ctx); err != nil {
		return err
	}
	for _, dir := range slices.Backward(dirs) {
		if err := os.Chmod(dir, c.modes.dir); err != nil {
			return jq.Sealed("make "+dir+" read-only", err)
		}
	}
	return nil
}

func (c *copying) nameable(goos string) error {
	for i := range c.files {
		name := c.files[i].path
		top, _, _ := strings.Cut(name, segmentSep)
		if gitAlias(top, goos) || !filepath.IsLocal(filepath.FromSlash(name)) {
			return jq.NewErrf("the content holds %q, which a copy cannot", name)
		}
	}
	return nil
}

func (c *copying) to(name string) string { return filepath.Join(c.dest, filepath.FromSlash(name)) }

// makeDirs makes each directory before the files in it, and names them all,
// dest first. The index can spell one directory in two ways, which are one on a
// disk that ignores case or normal form.
func (c *copying) makeDirs() ([]string, error) {
	dirs, made := []string{c.dest}, ownDirs(nil)
	for _, name := range c.dirNames() {
		dir := c.to(name)
		isNew, err := made.mkdir(dir, c.modes.dir|ownerDirPerm)
		if err != nil {
			return nil, jq.Sealed(opCreate+dir, err)
		}
		if isNew {
			dirs = append(dirs, dir)
		}
	}
	return dirs, nil
}

type ownDirs []fs.FileInfo

// mkdir makes dir, unless it is one that o made already.
func (o *ownDirs) mkdir(dir string, perm os.FileMode) (isNew bool, err error) {
	err = storepath.Mkdir(dir, perm)
	if errors.Is(err, fs.ErrExist) && o.has(dir) {
		return false, nil
	}
	if err != nil {
		return false, err //nolint:wrapcheck // the caller names the directory
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return false, err //nolint:wrapcheck // likewise
	}
	// Windows loads a file's identity on the first comparison, by path.
	_ = os.SameFile(info, info)
	*o = append(*o, info)
	return true, nil
}

// has is false for a link to one of them.
func (o *ownDirs) has(dir string) bool {
	info, err := os.Lstat(dir)
	return err == nil && info.IsDir() &&
		slices.ContainsFunc(*o, func(own fs.FileInfo) bool { return hostsandbox.SameFile(info, own) })
}

func (c *copying) dirNames() []string {
	want := map[string]bool{here: true}
	for i := range c.files {
		dir := c.files[i].path
		if c.files[i].kind != Module {
			dir = path.Dir(dir)
		}
		for ; !want[dir]; dir = path.Dir(dir) {
			want[dir] = true
		}
	}
	delete(want, here)
	return slices.Sorted(maps.Keys(want))
}

const here = "."
