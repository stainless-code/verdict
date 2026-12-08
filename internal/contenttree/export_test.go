package contenttree_test

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/contenttree"
)

var roomy = contenttree.ExportLimits{Files: 100, FileBytes: 1 << 20, TotalBytes: 1 << 20}

func keepAll(string) bool { return true }

func exported(t *testing.T, dir, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// awkwardCommit commits what a view must treat with care and returns the
// commit and the file the smudge filter would leave.
func awkwardCommit(t *testing.T, root string) (commit, marker string) {
	t.Helper()
	write(t, root, "dir/crlf.txt", "a\r\nb\n")
	write(t, root, "secret.env", "x\n")
	write(t, root, ".verdict/state/committed.json", "{}\n")
	write(t, root, ".gitattributes", "*.go filter=mark\n")
	marker = filepath.Join(t.TempDir(), "filter-ran")
	git(t, root, "config", "filter.mark.smudge", "touch '"+filepath.ToSlash(marker)+"'; cat")
	git(t, root, "config", "filter.mark.clean", "cat")
	git(t, root, "add", "-A", "-f")
	if runtime.GOOS != "windows" {
		if err := os.Symlink("/etc/hosts", filepath.Join(root, "link")); err != nil {
			t.Fatal(err)
		}
		git(t, root, "add", "link")
	}
	git(t, root, "commit", "-q", "-m", "d")
	return git(t, root, "rev-parse", "HEAD"), marker
}

// TestExportWritesTheRevisionNotTheCheckout pins that a view holds the blobs
// of what was asked for: a later edit, an untracked file, a link, a state file
// and a path the caller rejects all stay out, and no filter runs.
func TestExportWritesTheRevisionNotTheCheckout(t *testing.T) {
	root, g := repo(t)
	commit, marker := awkwardCommit(t, root)
	write(t, root, "app.go", "package changed\n")
	write(t, root, "untracked.go", "package untracked\n")

	dest := t.TempDir()
	got, err := g.Export(t.Context(), commit, dest, roomy, func(p string) bool { return p != "secret.env" })
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".gitattributes", ".gitignore", "app.go", "dir/crlf.txt"}
	if !slices.Equal(got, want) {
		t.Errorf("exported = %q, want %q", got, want)
	}
	if body := exported(t, dest, "app.go"); body != "package app\n" {
		t.Errorf("app.go = %q, want the committed blob", body)
	}
	if body := exported(t, dest, "dir/crlf.txt"); body != "a\r\nb\n" {
		t.Errorf("crlf.txt = %q, want the blob byte for byte", body)
	}
	absent(t, filepath.Join(dest, "link"), filepath.Join(dest, "secret.env"),
		filepath.Join(dest, "untracked.go"), filepath.Join(dest, ".verdict"), marker)
}

func absent(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s exists (err %v): it is not part of the view, or a filter ran", path, err)
		}
	}
}

func TestExportLimits(t *testing.T) {
	root, g := repo(t)
	write(t, root, "big.txt", strings.Repeat("x", 100))
	git(t, root, "add", "-A")
	staged := git(t, root, "write-tree")
	dest := t.TempDir()
	got, err := g.Export(t.Context(), staged, dest, contenttree.ExportLimits{Files: 10, FileBytes: 50, TotalBytes: 1000}, keepAll)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".gitignore", "app.go"}; !slices.Equal(got, want) {
		t.Errorf("exported = %q, want %q", got, want)
	}
	for name, limits := range map[string]contenttree.ExportLimits{
		"over the cap of 2":        {Files: 2, FileBytes: 1000, TotalBytes: 1000},
		"over the cap of 20 bytes": {Files: 10, FileBytes: 1000, TotalBytes: 20},
	} {
		if _, err := g.Export(t.Context(), staged, t.TempDir(), limits, keepAll); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("limits %+v: err = %v, want %q", limits, err, name)
		}
	}
}

// TestExportRefusesAMissingObject pins that a repository without the blob
// fails the export instead of writing a partial or empty file.
func TestExportRefusesAMissingObject(t *testing.T) {
	root, g := repo(t)
	id := git(t, root, "rev-parse", "HEAD:app.go")
	if err := os.Remove(filepath.Join(root, ".git", "objects", id[:2], id[2:])); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Export(t.Context(), "HEAD", t.TempDir(), roomy, keepAll); err == nil ||
		!strings.Contains(err.Error(), "not in the local repository") {
		t.Errorf("err = %v, want the missing object named", err)
	}
}

// TestExportedTreeIgnoresReplaceRefs pins that the tree named for a view is the
// one the view is read from: a replace ref points neither elsewhere.
func TestExportedTreeIgnoresReplaceRefs(t *testing.T) {
	root, g := repo(t)
	commit := git(t, root, "rev-parse", "HEAD")
	want := git(t, root, "rev-parse", "HEAD^{tree}")
	write(t, root, "app.go", "package other\n")
	git(t, root, "commit", "-q", "-am", "other")
	git(t, root, "replace", commit, "HEAD")

	got, err := g.ExportedTree(t.Context(), commit)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("tree = %q, want %q", got, want)
	}
}
