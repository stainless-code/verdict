//go:build linux || darwin

package run

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

// mapped opens a file to write it through memory, as a program can that had it
// open before the copy was made read-only.
func mapped(t *testing.T, name string) []byte {
	t.Helper()
	info, err := os.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(name, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := os.Chmod(name, info.Mode()); err != nil {
		t.Fatal(err)
	}
	page, err := syscall.Mmap(int(f.Fd()), 0, int(info.Size()), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Munmap(page); err != nil {
			t.Error(err)
		}
	})
	return page
}

// memoryDir is a folder on a memory filesystem, as /tmp is on many systems.
func memoryDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != goosLinux {
		t.Skip("no memory filesystem here")
	}
	dir, err := os.MkdirTemp("/dev/shm", "verdict-test-") //nolint:usetesting // t.TempDir may lie on a disk
	if err != nil {
		t.Skipf("no memory filesystem to write to: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func modified(t *testing.T, name string) (id string, at int64) {
	t.Helper()
	info, err := os.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	return identity(info), info.ModTime().UnixNano()
}

// Such a write can leave every time of the file as it was, on a memory
// filesystem for good and on APFS until the page reaches the disk.
func TestAWriteThroughAnEarlierMappingIsNamed(t *testing.T) {
	t.Parallel()
	for name, base := range map[string]func(*testing.T) string{
		"disk": func(t *testing.T) string { t.Helper(); return t.TempDir() }, "memory": memoryDir,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ws, root := fakeCanonical(t, map[string]string{"a.go": asWritten, "b.go": asWritten})
			ws.base = base(t)
			v, strays := viewOf(t, ws, root)
			page := mapped(t, filepath.Join(v.cwd, "a.go"))
			shut(t, v)
			writeMapped(t, filepath.Join(v.cwd, "a.go"), page)
			wantStrays(t, strays(), "a.go")
		})
	}
}

func writeMapped(t *testing.T, name string, page []byte) {
	t.Helper()
	id, time := modified(t, name)
	page[0] = '0'
	if nowID, now := modified(t, name); nowID == id && now == time {
		t.Log("no time of the file moved")
	}
}

// The next agent's copy must not get what was written into the first one the
// same way.
func TestAMappedWriteToTheFirstCopyRefusesTheNext(t *testing.T) {
	t.Parallel()
	ws, root := fakeCanonical(t, map[string]string{"a.go": asWritten})
	at := filepath.Join(ws.tree, "a.go")
	if err := os.Chmod(at, 0o600); err != nil {
		t.Fatal(err)
	}
	page := mapped(t, at)
	if err := os.Chmod(at, 0o400); err != nil {
		t.Fatal(err)
	}
	page[0] = '0'
	refusesNext(t, ws, root)
}
