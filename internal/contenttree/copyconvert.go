package contenttree

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// fromGit writes the files whose content is not their bytes on disk: git cleans
// them with every filter driver off, as [Git.Snapshot] has it do.
func (c *copying) fromGit(ctx context.Context) error {
	late, blobs := slices.Clone(c.convert), map[string]string{}
	for i := range c.files {
		if f := &c.files[i]; f.stored {
			late, blobs[c.to(f.path)] = append(late, f), f.id
		}
	}
	if err := c.converted(ctx, blobs); err != nil {
		return err
	}
	for _, f := range late {
		if err := f.finish(c.to(f.path), c.modes.of(f)); err != nil {
			return err
		}
	}
	return nil
}

func (f *found) finish(name string, mode os.FileMode) error {
	if err := os.Chmod(name, mode); err != nil {
		return jq.Sealed("make the copy read-only", err)
	}
	if err := f.sumOf(name); err != nil {
		return jq.Sealed("read the copy of "+f.path, err)
	}
	return nil
}

// sumOf notes the sum of a file that git had a part in writing.
func (f *found) sumOf(name string) error {
	in, err := os.Open(name)
	if err != nil {
		return err //nolint:wrapcheck // the path error names it
	}
	defer func() { _ = in.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, in); err != nil {
		return err //nolint:wrapcheck // likewise
	}
	sum.Sum(f.sum[:0])
	f.written = true
	return nil
}

// converted has git read the copy, and never the checkout: git looks whether a
// file is a link and then opens it by name, so one that takes its place in
// between would lead it elsewhere.
func (c *copying) converted(ctx context.Context, blobs map[string]string) error {
	if len(c.convert) == 0 {
		return c.git.writeCleaned(ctx, blobs)
	}
	return c.withGitIn(ctx, func(in Git) error { return c.convertIn(ctx, in, blobs) })
}

// withGitIn has git take the copy for its working tree, with the attributes of
// the checkout.
func (c *copying) withGitIn(ctx context.Context, do func(in Git) error) error {
	res, err := c.git.run(ctx, "", "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	attributes, err := c.git.attributesFor(ctx, c.dest)
	if err != nil {
		return err
	}
	lent, err := c.lendAttributes()
	if err != nil {
		return err
	}
	in := c.git
	in.Root, in.recheck = c.dest, &recheck{gitDir: strings.TrimRight(res.Stdout, "\r\n"), attributes: attributes, fresh: true}
	if err := do(in); err != nil {
		return err
	}
	for _, name := range lent {
		if err := storepath.Remove(name); err != nil {
			return jq.Sealed("take the lent attributes out of the copy", err)
		}
	}
	return nil
}

func (c *copying) convertIn(ctx context.Context, in Git, blobs map[string]string) error {
	b := c.batch()
	clean, _, err := in.cleaned(ctx, c.index, b.entries)
	if err != nil {
		return err
	}
	var expanded []string
	for i, e := range b.entries {
		if c.attrs[e.path].expands {
			expanded = append(expanded, e.path)
			continue
		}
		blobs[b.files[i]] = clean[e.path]
		if err := os.Chmod(b.files[i], ownerFilePerm); err != nil {
			return jq.Sealed("make room for "+e.path, err)
		}
	}
	if err := in.writeCleaned(ctx, blobs); err != nil {
		return err
	}
	return in.expand(ctx, b, clean, expanded, c.dest)
}

func (c *copying) batch() *hashBatch {
	b := &hashBatch{modes: map[string][2]string{}}
	for _, f := range c.convert {
		mode := fileMode
		if f.exec {
			mode = execMode
		}
		b.add(c.to(f.path), mode, f.entry)
	}
	return b
}

const attributesFile = ".gitattributes"

// lendAttributes gives the copy each .gitattributes that counts for a file to
// convert and that it lacks because nobody tracks it, and names what it gave.
func (c *copying) lendAttributes() ([]string, error) {
	var lent []string
	for _, dir := range c.convertDirs() {
		to := c.to(path.Join(dir, attributesFile))
		if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		given, err := c.git.lend(dir, to)
		if err != nil {
			return nil, err
		}
		if given {
			lent = append(lent, to)
		}
	}
	return lent, nil
}

func (g Git) lend(dir, to string) (bool, error) {
	body, err := g.attributesIn(dir)
	if body == nil || err != nil {
		return false, err
	}
	if err := os.WriteFile(to, body, ownerFilePerm); err != nil {
		return false, jq.Sealed("lend "+to, err)
	}
	return true, nil
}

func (c *copying) convertDirs() []string {
	dirs := map[string]bool{here: true}
	for _, f := range c.convert {
		for dir := path.Dir(f.path); !dirs[dir]; dir = path.Dir(dir) {
			dirs[dir] = true
		}
	}
	return slices.Sorted(maps.Keys(dirs))
}

// attributesIn is nil where git finds none either: it reads no attributes
// through a link.
func (g Git) attributesIn(name string) ([]byte, error) {
	dir, err := g.openDir(name)
	if err != nil {
		return nil, unlessNone(err)
	}
	defer func() { _ = dir.Close() }()
	in, err := openIn(dir, attributesFile)
	if err != nil {
		return nil, unlessNone(err)
	}
	defer func() { _ = in.Close() }()
	body, err := io.ReadAll(in)
	if err != nil {
		return nil, jq.Sealed("read "+path.Join(name, attributesFile), err)
	}
	return body, nil
}

func unlessNone(err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errBehindLink) || errors.Is(err, errNotItself) {
		return nil
	}
	return err
}
