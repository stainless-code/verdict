package contenttree

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
)

// The link appears between the look at a directory and its opening, and leads
// to another one of the checkout, which [os.Root] alone would follow.
func TestOpenDirRefusesALinkMadeWhileItLooks(t *testing.T) {
	for _, name := range []string{"conf", "deep"} {
		t.Run(name, func(t *testing.T) { openDirSwapped(t, name) })
	}
}

func openDirSwapped(t *testing.T, name string) {
	t.Helper()
	g := Git{Root: t.TempDir()}
	makeDirs(t, g, "conf/deep", "ignored/deep", "conf/ignored")
	swapped := swapWhenSeen(t, name)
	dir, err := g.openDir("conf/deep")
	if err == nil {
		_ = dir.Close()
	}
	if !*swapped || !errors.Is(err, errBehindLink) {
		t.Errorf("swapped = %t, err = %v, want %v", *swapped, err, errBehindLink)
	}
}

func makeDirs(t *testing.T, g Git, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.MkdirAll(g.path(name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func swapWhenSeen(t *testing.T, name string) *bool {
	t.Helper()
	was, swapped := dirSeen, false
	t.Cleanup(func() { dirSeen = was })
	dirSeen = func(at string) {
		if swapped || filepath.Base(at) != name {
			return
		}
		swapped = true
		if err := os.Rename(at, at+".was"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("ignored", at); err != nil {
			t.Skipf("no symlink here: %v", err)
		}
	}
	return &swapped
}

func TestCopyBytesFindsACRLFWhereverItLies(t *testing.T) {
	t.Parallel()
	for body, crlf := range map[string]bool{
		"": false, "one\ntwo\n": false, "cr\r": false, "cr\rx": false, "\r\n": true, "abc\r\n": true, "abcd\r\nx": true,
	} {
		for size := 1; size <= 8; size++ {
			requireCRLF(t, body, crlf, strings.NewReader(body), size)
			requireCRLF(t, body, crlf, iotest.OneByteReader(strings.NewReader(body)), size)
			requireCRLF(t, body, crlf, iotest.DataErrReader(strings.NewReader(body)), size)
		}
	}
}

func requireCRLF(t *testing.T, body string, want bool, in io.Reader, buffer int) {
	t.Helper()
	var out bytes.Buffer
	n, crlf, err := copyBytes(&out, in, make([]byte, buffer), false)
	if err != nil || crlf != want {
		t.Errorf("%q, %T, buffer of %d: crlf = %t, %v", body, in, buffer, crlf, err)
	}
	if !want && (out.String() != body || n != int64(len(body))) {
		t.Errorf("%q, %T, buffer of %d: copied %d bytes, %q", body, in, buffer, n, out.String())
	}
}

func TestCopyBytesKeepsACRLFThatGitKeeps(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if _, crlf, err := copyBytes(&out, strings.NewReader("a\r\nb"), make([]byte, 2), true); crlf || err != nil || out.String() != "a\r\nb" {
		t.Errorf("crlf = %t, %q, %v", crlf, out.String(), err)
	}
}

func TestSteadyReadsAFileAgainThatGrewUnderIt(t *testing.T) {
	t.Parallel()
	in, out := openFile(t, "first\n"), openFile(t, "")
	const second = "second, and longer\n"
	grow := sync.OnceFunc(func() {
		if err := os.WriteFile(in.Name(), []byte(second), 0o600); err != nil {
			t.Error(err)
		}
	})
	c := copying{read: grow}
	if _, err := c.steady(out, in, make([]byte, 64), false); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(out.Name()); err != nil || string(got) != second {
		t.Errorf("the copy holds %q, %v", got, err)
	}
}

func openFile(t *testing.T, body string) *os.File {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(t.TempDir(), "f"), os.O_RDWR|os.O_CREATE, 0o600)
	if err == nil {
		_, err = f.WriteString(body)
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestNameableRefusesWhatIsAGitFolderThere(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, goos string
		ok         bool
	}{
		{"src/x.go", "windows", true},
		{"GIT~1/config", "windows", false},
		{"GIT~1/config", "linux", true},
		{".GIT", "darwin", false},
		{"../x", "linux", false},
		{"/x", "linux", false},
	} {
		c := copying{files: []found{{path: tc.name}}}
		if err := c.nameable(tc.goos); (err == nil) != tc.ok {
			t.Errorf("%s on %s: err = %v", tc.name, tc.goos, err)
		}
	}
}

func TestOpenInTakesTheFileThatReplacedTheOneItOpened(t *testing.T) {
	t.Run("saved by an editor", func(t *testing.T) {
		openSwapped(t, func(root *os.Root) error { return root.Rename("new", "f") }, "new", nil)
	})
	t.Run("deleted", func(t *testing.T) {
		openSwapped(t, func(root *os.Root) error { return root.Remove("f") }, "", fs.ErrNotExist)
	})
	t.Run("a link to a neighbor", func(t *testing.T) {
		openSwapped(t, func(root *os.Root) error { return errors.Join(root.Remove("f"), root.Symlink("new", "f")) }, "", errNotItself)
	})
}

func openSwapped(t *testing.T, swap func(*os.Root) error, want string, wantErr error) {
	t.Helper()
	root := rootWith(t, "f", "new")
	was := fileOpened
	t.Cleanup(func() { fileOpened = was })
	once := sync.OnceValue(func() error { return swap(root) })
	fileOpened = func(string) {
		if err := once(); err != nil {
			t.Skipf("not possible here: %v", err)
		}
	}
	if body, err := readIn(root, "f"); !errors.Is(err, wantErr) || body != want {
		t.Errorf("read %q, %v; want %q, %v", body, err, want, wantErr)
	}
}

func rootWith(t *testing.T, names ...string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	for _, name := range names {
		if err := root.WriteFile(name, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func readIn(root *os.Root, name string) (string, error) {
	f, err := openIn(root, name)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(f)
	return string(raw), err
}

// What is there already was not made by this copy.
func TestMakeDirsTakesNoFolderOfSomeoneElse(t *testing.T) {
	t.Parallel()
	for what, plant := range map[string]func(root *os.Root) error{
		"folder": func(root *os.Root) error { return root.Mkdir("dir", 0o700) },
		"file":   func(root *os.Root) error { return root.WriteFile("dir", nil, 0o600) },
		"link":   func(root *os.Root) error { return root.Symlink(".", "dir") },
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			requireNotEntered(t, plant)
		})
	}
}

func requireNotEntered(t *testing.T, plant func(*os.Root) error) {
	t.Helper()
	root := rootWith(t)
	if err := plant(root); err != nil {
		t.Skipf("not possible here: %v", err)
	}
	c := copying{dest: root.Name(), files: []found{{path: "dir/one"}}}
	if _, err := c.makeDirs(); err == nil {
		t.Error("the copy went into it")
	}
}

func TestOwnDirsHasOnlyWhatItMade(t *testing.T) {
	t.Parallel()
	root := rootWith(t)
	at := func(name string) string { return filepath.Join(root.Name(), name) }
	var own ownDirs
	isNew, err := own.mkdir(at("mine"))
	if err := errors.Join(err, root.Mkdir("other", 0o700)); err != nil || !isNew {
		t.Fatal(isNew, err)
	}
	if !own.has(at("mine")) {
		t.Error("the folder it made is not known")
	}
	if own.has(at("other")) {
		t.Error("a folder it did not make is taken for its own")
	}
	if err := root.Symlink("mine", "link"); err == nil && own.has(at("link")) {
		t.Error("a link to the folder is taken for it")
	}
}
