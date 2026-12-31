package contenttree

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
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

// copyFile writes the bytes of one file, and reports whether git may store it
// in another form. Each name is taken once, also on a disk where two of the
// index are one file.
func (c *copying) copyFile(dir *os.Root, f *found, buf []byte) (convert bool, err error) {
	in, err := openIn(dir, path.Base(f.path))
	if errors.Is(err, fs.ErrNotExist) {
		f.kind = absent // deleted since the look
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(c.to(f.path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, c.modes.of(f))
	if err != nil {
		return false, err //nolint:wrapcheck // the path error names it
	}
	hashed := &summed{File: out, sum: sha256.New()}
	crlf, err := c.steady(hashed, in, buf)
	f.sum, f.written = hashed.total(), true
	attrs := c.attrs[f.path]
	return attrs.expands || crlf && !attrs.raw, errors.Join(err, out.Close()) //nolint:wrapcheck // the path errors name it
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

// summed is a file with the sum of what was written to it, which another
// program that writes to it cannot change.
type summed struct {
	*os.File

	sum hash.Hash
}

func (s *summed) Write(chunk []byte) (int, error) {
	_, _ = s.sum.Write(chunk)
	return s.File.Write(chunk) //nolint:wrapcheck // the path error names it
}

func (s *summed) total() (sum [sha256.Size]byte) {
	s.sum.Sum(sum[:0])
	return sum
}

func (s *summed) restart() error {
	s.sum.Reset()
	_, err := s.Seek(0, io.SeekStart)
	return errors.Join(err, s.Truncate(0)) //nolint:wrapcheck // the path errors name the file
}

func (c *copying) steady(out *summed, in *os.File, buf []byte) (crlf bool, err error) {
	for read := 1; ; read++ {
		crlf, same, err := c.readOnce(out, in, buf)
		if err != nil || same || read == reads {
			return crlf, err
		}
		time.Sleep(settling)
		_, err = in.Seek(0, io.SeekStart)
		if err := errors.Join(err, out.restart()); err != nil {
			return false, err //nolint:wrapcheck // the path errors name the file
		}
	}
}

func (c *copying) readOnce(out io.Writer, in *os.File, buf []byte) (crlf, same bool, err error) {
	before, err := in.Stat()
	if err != nil {
		return false, false, err //nolint:wrapcheck // the path error names it
	}
	size, crlf, err := copyBytes(out, in, buf)
	if err != nil {
		return false, false, err
	}
	if c.read != nil {
		c.read()
	}
	after, err := in.Stat()
	if err != nil {
		return false, false, err //nolint:wrapcheck // likewise
	}
	return crlf, size == after.Size() && size == before.Size() && after.ModTime().Equal(before.ModTime()), nil
}

// copyBytes also reports whether a CRLF went by: git may store such a file with
// LF, which it alone decides.
func copyBytes(out io.Writer, in io.Reader, buf []byte) (size int64, crlf bool, err error) {
	var ends lineEnds
	for {
		n, rerr := in.Read(buf)
		ends.look(buf[:n])
		if _, err := out.Write(buf[:n]); err != nil {
			return size, false, err //nolint:wrapcheck // the path error names it
		}
		size += int64(n)
		if rerr != nil {
			return size, ends.crlf, unlessEOF(rerr)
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
	crlf bool
	cr   bool // the last chunk ended with one
}

func (l *lineEnds) look(chunk []byte) {
	if l.crlf || len(chunk) == 0 {
		return
	}
	l.crlf = l.cr && chunk[0] == '\n' || bytes.Contains(chunk, []byte("\r\n"))
	l.cr = bytes.HasSuffix(chunk, []byte("\r"))
}
