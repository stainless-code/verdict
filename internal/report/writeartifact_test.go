package report

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

func TestWriteArtifactKeepsTheLinkAndTheMode(t *testing.T) {
	skipWithoutPOSIXModes(t)
	target, link := seedLink(t)
	if ref := writeArtifact(&core.FileArtifact{Path: link, Content: []byte("# new\n")}); ref != nil {
		t.Fatalf("writeArtifact(%s) = %q %q; want success", link, ref.Code, ref.Message)
	}
	checkLink(t, link, target)
	checkFile(t, target, "# new\n", 0o640)
}

func TestWriteArtifactRefusalKeepsTheOldFile(t *testing.T) {
	skipWithoutPOSIXModes(t)
	path := seedUnwritable(t)
	ref := writeArtifact(&core.FileArtifact{Path: path, Content: []byte("new report\n")})
	if ref == nil {
		t.Fatal("want a report-failed refusal, got success")
	}
	if ref.Code != "report-failed" {
		t.Errorf("code = %q; want report-failed", ref.Code)
	}
	if !strings.Contains(ref.Message, path) {
		t.Errorf("message = %q; want it to name %s", ref.Message, path)
	}
	checkFile(t, path, "old\n", 0o644)
}

// skipWithoutPOSIXModes skips a test that reads or denies POSIX permission
// bits, which Windows does not model (a directory mode cannot deny creation
// and every file reports 0666).
func skipWithoutPOSIXModes(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not model POSIX permission bits")
	}
}

func seedLink(t *testing.T) (target, link string) {
	t.Helper()
	dir := t.TempDir()
	target, link = filepath.Join(dir, "review.md"), filepath.Join(dir, "out.md")
	if err := os.WriteFile(target, []byte("old\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("this platform cannot create symlinks here: %v", err)
	}
	return target, link
}

func seedUnwritable(t *testing.T) (path string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	path = filepath.Join(dir, "report.md")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Errorf("restore directory mode: %v", err)
		}
	})
	return path
}

func checkLink(t *testing.T, link, target string) {
	t.Helper()
	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("output mode = %v; want the symlink preserved", fi.Mode())
	}
	if dest, err := os.Readlink(link); err != nil {
		t.Fatal(err)
	} else if dest != target {
		t.Errorf("link destination = %q; want %q", dest, target)
	}
}

func checkFile(t *testing.T, path, want string, mode os.FileMode) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != want {
		t.Errorf("%s content = %q; want %q", filepath.Base(path), raw, want)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != mode {
		t.Errorf("%s mode = %o; want %o", filepath.Base(path), fi.Mode().Perm(), mode)
	}
}
