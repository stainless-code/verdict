package contenttree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"runtime"

	"github.com/stainless-code/verdict/internal/jq"
)

// copied puts the content into dest and names what it put there. Verdict opens
// each file of the checkout and checks it, as [Git.Copy] does, and git reads
// dest alone.
func (g Git) copied(ctx context.Context, records *bytes.Buffer, entries []entry, dest string) (st staged, err error) {
	c := copying{git: g, dest: dest, index: entries, modes: writable}
	if c.files, err = c.look(ctx, entries); err != nil {
		return staged{}, err
	}
	if _, err := c.makeDirs(); err != nil {
		return staged{}, err
	}
	if err := c.inDirs(ctx, writers(runtime.GOOS), c.files, c.copyFiles); err != nil {
		return staged{}, err
	}
	batch := hashBatch{modes: map[string][2]string{}, index: entries}
	c.convert = nil
	for i := range c.files {
		if err := c.record(ctx, records, &batch, &c.files[i]); err != nil {
			return staged{}, err
		}
	}
	err = c.withGitIn(ctx, func(in Git) error {
		st, err = in.hashFiles(ctx, records, &batch, dest)
		return err
	})
	return st, err
}

func (c *copying) record(ctx context.Context, records *bytes.Buffer, batch *hashBatch, f *found) error {
	switch f.kind {
	case Module:
		fmt.Fprintf(records, recordFmt, f.mode, f.id, f.path)
	case Link:
		target, err := c.git.readLink(f.path)
		if err != nil {
			return jq.Sealed("read link "+f.path, err)
		}
		if err := makeLink(target, c.to(f.path)); err != nil {
			return err
		}
		return c.git.stageLink(ctx, records, f.path, target)
	case Regular:
		batch.add(c.to(f.path), f.now, f.entry)
		// Git may clean any of them, so all their attributes count.
		c.convert = append(c.convert, f)
	case absent:
	}
	return nil
}

func (g Git) readLink(name string) (string, error) {
	dir, err := g.openDir(path.Dir(name))
	if err != nil {
		return "", err
	}
	defer func() { _ = dir.Close() }()
	return dir.Readlink(path.Base(name)) //nolint:wrapcheck // the caller names the link
}

// makeLink makes a symbolic link. Where links cannot be made (Windows without
// the privilege) it writes the target as a file, as git does with core.symlinks
// off.
func makeLink(target, to string) error {
	err := os.Symlink(target, to)
	if err == nil {
		return nil
	}
	if errors.Is(err, fs.ErrExist) {
		return jq.Sealed(opCreate+to, err)
	}
	return writeFile(to, []byte(target), false)
}
