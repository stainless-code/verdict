package contenttree

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// writers is how many files are written at a time. Windows is slower with more
// than one.
func writers(goos string) int {
	if goos == goosWindows {
		return 1
	}
	return readers()
}

func readers() int { return min(runtime.GOMAXPROCS(0), maxReaders) }

const (
	maxReaders = 8
	// dirBatch is how many files of one directory one goroutine takes at a time.
	dirBatch = 256
)

func byDir(files []found) [][]*found {
	var batches [][]*found
	last := map[string]int{}
	for i := range files {
		f := &files[i]
		if f.kind != Regular || f.stored {
			continue
		}
		dir := path.Dir(f.path)
		at, ok := last[dir]
		if !ok || len(batches[at]) == dirBatch {
			at = len(batches)
			last[dir] = at
			batches = append(batches, nil)
		}
		batches[at] = append(batches[at], f)
	}
	return batches
}

// inDirs calls visit with files of one directory at a time and that directory
// of the checkout. Where it is gone, or a link that leads to none of the files,
// they are absent.
func (c *copying) inDirs(ctx context.Context, n int, files []found, visit func(*os.Root, []*found) error) error {
	batches := byDir(files)
	return parallel(ctx, n, len(batches), func(i int) error {
		dir, err := c.git.openDir(path.Dir(batches[i][0].path))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			for _, f := range batches[i] {
				f.kind = absent
			}
			return nil
		case errors.Is(err, errBehindLink):
			return c.git.behindLink(batches[i])
		case err != nil:
			return err
		}
		defer func() { _ = dir.Close() }()
		return visit(dir, batches[i])
	})
}

// parallel does the jobs with n goroutines and stops at the first error.
func parallel(ctx context.Context, n, jobs int, do func(int) error) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var next atomic.Int64
	work := func() {
		for i := int(next.Add(1)) - 1; i < jobs && ctx.Err() == nil; i = int(next.Add(1)) - 1 {
			if err := do(i); err != nil {
				stop(err)
			}
		}
	}
	var wg sync.WaitGroup
	for range min(n, jobs) {
		wg.Go(work)
	}
	wg.Wait()
	return context.Cause(ctx) //nolint:wrapcheck // the first error of do, or the caller's own deadline
}

var errBehindLink = jq.NewErr("a folder on the way to it is a symbolic link now; " +
	"put the folder back, or take the file out of the index")

// dirSeen runs between the look at a directory and its opening.
var dirSeen = func(string) {}

// openDir opens a directory of the checkout without following a link on the
// way to it. What is opened stays that directory, whatever takes its name.
func (g Git) openDir(name string) (*os.Root, error) {
	at, err := os.OpenRoot(g.Root)
	if err != nil {
		return nil, jq.Sealed("open "+g.Root, err)
	}
	if name == here {
		return at, nil
	}
	for part := range strings.SplitSeq(name, segmentSep) {
		next, err := openBelow(at, part)
		_ = at.Close()
		if err != nil {
			return nil, err
		}
		at = next
	}
	return at, nil
}

func openBelow(at *os.Root, name string) (*os.Root, error) {
	held, err := hostsandbox.HoldIn(at, name)
	switch {
	case errors.Is(err, hostsandbox.ErrNotItself):
		return nil, errBehindLink
	case err != nil:
		return nil, err //nolint:wrapcheck // the caller asks for fs.ErrNotExist
	}
	defer held.Close()
	if storepath.IsLink(held.Info.Mode()) {
		return nil, errBehindLink
	}
	dirSeen(filepath.Join(at.Name(), name))
	dir, err := at.OpenRoot(name)
	if err != nil {
		return nil, jq.Sealed("open "+filepath.Join(at.Name(), name), err)
	}
	if opened, err := dir.Stat(here); err != nil || !hostsandbox.SameFile(opened, held.Info) {
		_ = dir.Close()
		return nil, errBehindLink
	}
	return dir, nil
}

// behindLink refuses a file whose directory is a link now, as git does. One
// that the link does not lead to is deleted, and no refusal.
func (g Git) behindLink(files []*found) error {
	for _, f := range files {
		info, err := os.Lstat(g.path(f.path))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			f.kind = absent
		case err != nil || info.Mode().IsRegular():
			return jq.Sealed("copy "+f.path, errBehindLink)
		case info.Mode()&fs.ModeSymlink != 0:
			f.kind = Link
		default:
			f.kind = absent
		}
	}
	return nil
}

func (c *copying) look(ctx context.Context, entries []entry) ([]found, error) {
	files := make([]found, len(entries))
	for i, e := range entries {
		files[i] = found{entry: e}
		if e.mode == gitlinkMode {
			files[i].kind = Module
		}
	}
	err := c.inDirs(ctx, readers(), files, lookAt)
	return slices.DeleteFunc(files, func(f found) bool { return f.kind == absent }), err
}

func lookAt(dir *os.Root, files []*found) error {
	for _, f := range files {
		if err := f.look(dir); err != nil {
			return jq.Sealed("inspect "+f.path, err)
		}
	}
	return nil
}

func (f *found) look(dir *os.Root) error {
	info, err := dir.Lstat(path.Base(f.path))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		f.kind = absent
	case err != nil:
		return err //nolint:wrapcheck // the caller names the path
	case info.Mode()&fs.ModeSymlink != 0:
		f.kind = Link
	case info.Mode().IsRegular():
		f.now = fileModeOf(f.entry, info)
		f.exec = f.now == execMode
	default:
		f.kind = absent
	}
	return nil
}
