package contenttree

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"time"

	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
)

const (
	copyBuffer = 128 << 10

	// reads is how often a file that changes under the copy is read. The last one
	// counts, as with a file that some program writes to all the time.
	reads    = 3
	settling = 20 * time.Millisecond
)

func (c *copying) copyFiles(dir *os.Root, files []*found) error {
	buf := make([]byte, copyBuffer)
	var convert []*found
	for _, f := range files {
		git, err := c.copyFile(dir, f, buf)
		if err != nil {
			return jq.Sealed("copy "+f.path, err)
		}
		if git {
			convert = append(convert, f)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.convert = append(c.convert, convert...)
	return nil
}

// copyFile writes one file, or reports that git may store it in another form,
// and then leaves one for git's to replace. So each name is taken once, also on
// a disk where two of the index are one file.
func (c *copying) copyFile(dir *os.Root, f *found, buf []byte) (convert bool, err error) {
	attrs, name := c.attrs[f.path], c.to(f.path)
	if attrs.expands {
		return true, claim(name)
	}
	in, err := openIn(dir, path.Base(f.path))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // deleted since the look
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, f.perm())
	if err != nil {
		return false, err //nolint:wrapcheck // the path error names it
	}
	convert, err = c.steady(out, in, buf, attrs.raw)
	if err := errors.Join(err, out.Close()); err != nil || !convert {
		return false, err //nolint:wrapcheck // the path errors name it
	}
	return true, os.Chmod(name, ownerFilePerm) //nolint:wrapcheck // the path error names it
}

func claim(name string) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, ownerFilePerm)
	if err != nil {
		return err //nolint:wrapcheck // the path error names it
	}
	return f.Close() //nolint:wrapcheck // likewise
}

var errNotItself = jq.NewErr("was replaced while it was copied")

// fileOpened runs between the opening of a file and the look at its name.
var fileOpened = func(string) {}

// openIn opens a regular file of dir, and not what a link leads to. A file that
// another one replaces meanwhile, as editors do to save it, is opened again.
func openIn(dir *os.Root, name string) (*os.File, error) {
	for range reads {
		if f, err := openOnce(dir, name); !errors.Is(err, errReplaced) {
			return f, err
		}
	}
	return nil, errNotItself
}

var errReplaced = jq.NewErr("another file has its name now")

func openOnce(dir *os.Root, name string) (*os.File, error) {
	f, err := noblock.OpenIn(dir, name)
	if err == nil {
		fileOpened(name)
		if itself(dir, name, f) {
			return f, nil
		}
		_ = f.Close()
	}
	entry, lerr := dir.Lstat(name)
	switch {
	case errors.Is(lerr, fs.ErrNotExist):
		return nil, lerr //nolint:wrapcheck // the caller asks for fs.ErrNotExist
	case lerr != nil || !entry.Mode().IsRegular():
		return nil, errNotItself
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return nil, err //nolint:wrapcheck // the caller names the path
	}
	return nil, errReplaced
}

// itself asks for the name while f is open, so no other file can have the
// identity of f.
func itself(dir *os.Root, name string, f *os.File) bool {
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() {
		return false
	}
	entry, err := dir.Lstat(name)
	return err == nil && hostsandbox.SameFile(entry, opened)
}

func (c *copying) steady(out, in *os.File, buf []byte, raw bool) (convert bool, err error) {
	for read := 1; ; read++ {
		crlf, same, err := c.readOnce(out, in, buf, raw)
		if err != nil || crlf || same || read == reads {
			return crlf, err
		}
		time.Sleep(settling)
		if err := again(out, in); err != nil {
			return false, err
		}
	}
}

func (c *copying) readOnce(out, in *os.File, buf []byte, raw bool) (crlf, same bool, err error) {
	before, err := in.Stat()
	if err != nil {
		return false, false, err //nolint:wrapcheck // the path error names it
	}
	size, crlf, err := copyBytes(out, in, buf, raw)
	if err != nil || crlf {
		return crlf, false, err
	}
	if c.read != nil {
		c.read()
	}
	after, err := in.Stat()
	if err != nil {
		return false, false, err //nolint:wrapcheck // likewise
	}
	return false, size == after.Size() && size == before.Size() && after.ModTime().Equal(before.ModTime()), nil
}

func again(out, in *os.File) error {
	_, inErr := in.Seek(0, io.SeekStart)
	_, outErr := out.Seek(0, io.SeekStart)
	return errors.Join(inErr, outErr, out.Truncate(0)) //nolint:wrapcheck // the path errors name the file
}

// copyBytes stops at the first CRLF unless raw: git may store such a file with
// LF, which it alone decides.
func copyBytes(out io.Writer, in io.Reader, buf []byte, raw bool) (size int64, crlf bool, err error) {
	seen := lineEnds{off: raw}
	for {
		n, rerr := in.Read(buf)
		if seen.crlf(buf[:n]) {
			return size, true, nil
		}
		if _, err := out.Write(buf[:n]); err != nil {
			return size, false, err //nolint:wrapcheck // the path error names it
		}
		size += int64(n)
		if rerr != nil {
			return size, false, unlessEOF(rerr)
		}
	}
}

func unlessEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// lineEnds looks for a CRLF in a file that it gets in chunks.
type lineEnds struct {
	off bool
	cr  bool // the last chunk ended with one
}

func (l *lineEnds) crlf(chunk []byte) bool {
	if l.off || len(chunk) == 0 {
		return false
	}
	found := l.cr && chunk[0] == '\n' || bytes.Contains(chunk, []byte("\r\n"))
	l.cr = bytes.HasSuffix(chunk, []byte("\r"))
	return found
}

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
		if err := os.Chmod(c.to(f.path), f.perm()); err != nil {
			return jq.Sealed("make the copy read-only", err)
		}
	}
	return nil
}

func (c *copying) converted(ctx context.Context, blobs map[string]string) error {
	if len(c.convert) == 0 {
		return c.git.writeCleaned(ctx, blobs)
	}
	b := c.batch()
	clean, _, err := c.git.cleaned(ctx, c.index, b.entries)
	if err != nil {
		return err
	}
	var expanded []string
	for i, e := range b.entries {
		if c.attrs[e.path].expands {
			expanded = append(expanded, e.path)
		} else {
			blobs[b.files[i]] = clean[e.path]
		}
	}
	if err := c.git.writeCleaned(ctx, blobs); err != nil {
		return err
	}
	return c.git.expand(ctx, b, clean, expanded, c.dest)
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
