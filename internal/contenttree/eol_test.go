package contenttree_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/contenttree"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
)

func commandConfig(t *testing.T, kv ...string) {
	t.Helper()
	n, err := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	if err != nil {
		t.Fatalf("GIT_CONFIG_COUNT: %v", err)
	}
	for i := 0; i+1 < len(kv); i += 2 {
		t.Setenv("GIT_CONFIG_KEY_"+strconv.Itoa(n), kv[i])
		t.Setenv("GIT_CONFIG_VALUE_"+strconv.Itoa(n), kv[i+1])
		n++
	}
	t.Setenv("GIT_CONFIG_COUNT", strconv.Itoa(n))
}

func checkoutAfresh(t *testing.T, root string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	git(t, root, append([]string{"checkout", "--"}, rels...)...)
}

func addedTree(t *testing.T, root string) string {
	t.Helper()
	index := copyIndex(t, root)
	runIndexed(t, root, index, "add", "-u")
	return runIndexed(t, root, index, "write-tree")
}

func copyIndex(t *testing.T, root string) string {
	t.Helper()
	index := filepath.Join(t.TempDir(), "index")
	src := filepath.Join(root, ".git", "index")
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(index, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(index, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	return index
}

func runIndexed(t *testing.T, root, index string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+index)
	cmd.WaitDelay = 10 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, stderr.String())
	}
	return string(bytes.TrimSpace(out))
}

func TestCRLFCheckoutNamesTheCommittedTree(t *testing.T) {
	root, _ := repo(t)
	committed := map[string]string{
		"lf.txt":         "one\ntwo\n",
		"win.bat":        "@echo off\r\nexit 0\r\n",
		"blob.dat":       "x\r\ny\r\n",
		"raw.txt":        "r\r\ns\r\n",
		".gitattributes": "*.dat binary\nraw.txt -text\n",
		"dir/nested.go":  "package dir\n",
	}
	for rel, body := range committed {
		write(t, root, rel, body)
	}
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "lf")
	head := git(t, root, "rev-parse", "HEAD^{tree}")
	commandConfig(t, "core.autocrlf", "true")
	checkoutAfresh(t, root, "lf.txt", "app.go", "dir/nested.go", "win.bat", "blob.dat", "raw.txt")
	requireBytes(t, filepath.Join(root, "lf.txt"), "one\r\ntwo\r\n")
	g := contenttree.Git{Cmdr: coreexec.Runner{}, Root: root}
	if got := mustTree(t, g); got != head {
		t.Fatalf("CRLF checkout named %s, want the commit's tree %s", got, head)
	}
	snap := snapshot(t, g)
	if snap.content.Tree != head {
		t.Fatalf("CRLF snapshot named %s, want the commit's tree %s", snap.content.Tree, head)
	}
	for rel, body := range committed {
		requireBytes(t, filepath.Join(snap.dir, filepath.FromSlash(rel)), body)
	}
	requireBytes(t, filepath.Join(snap.dir, "app.go"), "package app\n")
	write(t, root, "lf.txt", "one\r\nthree\r\n")
	write(t, root, "blob.dat", "x\r\nz\r\n")
	edited := mustTree(t, g)
	if want := addedTree(t, root); edited != want {
		t.Errorf("edited CRLF checkout named %s, want git add's %s", edited, want)
	}
	if blob := gitRaw(t, root, "cat-file", "blob", edited+":lf.txt"); blob != "one\nthree\n" {
		t.Errorf("edited lf.txt named as %q, want LF", blob)
	}
	if blob := gitRaw(t, root, "cat-file", "blob", edited+":blob.dat"); blob != "x\r\nz\r\n" {
		t.Errorf("edited binary named as %q, want its bytes", blob)
	}
}

func TestEolAttributeCheckoutNamesTheCommittedTree(t *testing.T) {
	root, g := repo(t)
	write(t, root, ".gitattributes", "*.txt text eol=crlf\nwide.txt working-tree-encoding=UTF-16LE\n")
	write(t, root, "notes.txt", "a\nb\n")
	write(t, root, "wide.txt", "h\x00i\x00\r\x00\n\x00")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "eol")
	head := git(t, root, "rev-parse", "HEAD^{tree}")
	checkoutAfresh(t, root, "notes.txt", "wide.txt")
	requireBytes(t, filepath.Join(root, "notes.txt"), "a\r\nb\r\n")
	if got := mustTree(t, g); got != head {
		t.Fatalf("eol=crlf checkout named %s, want the commit's tree %s", got, head)
	}
	snap := snapshot(t, g)
	if snap.content.Tree != head {
		t.Fatalf("eol=crlf snapshot named %s, want the commit's tree %s", snap.content.Tree, head)
	}
	requireBytes(t, filepath.Join(snap.dir, "notes.txt"), "a\nb\n")
	requireBytes(t, filepath.Join(snap.dir, "wide.txt"), "h\x00i\x00\r\x00\n\x00")
	if blob := gitRaw(t, root, "cat-file", "blob", head+":wide.txt"); blob != "hi\n" {
		t.Errorf("wide.txt committed as %q, want its UTF-8 form", blob)
	}
}

func TestIdentPathIsSnapshottedAsCheckoutWritesIt(t *testing.T) {
	root, g := repo(t)
	write(t, root, ".gitattributes", "id.txt ident\n")
	write(t, root, "id.txt", "hello $Id$ world\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "ident")
	head := git(t, root, "rev-parse", "HEAD^{tree}")
	checkoutAfresh(t, root, "id.txt")
	blob := git(t, root, "rev-parse", "HEAD:id.txt")
	checkedOut := "hello $Id: " + blob + " $ world\n"
	requireBytes(t, filepath.Join(root, "id.txt"), checkedOut)
	snap := snapshot(t, g)
	if snap.content.Tree != head {
		t.Fatalf("ident snapshot named %s, want the commit's tree %s", snap.content.Tree, head)
	}
	requireBytes(t, filepath.Join(snap.dir, "id.txt"), checkedOut)
}

func TestDeletedAttributesFileExpandsNoIdent(t *testing.T) {
	root, g := repo(t)
	write(t, root, ".gitattributes", "id.txt ident\n")
	write(t, root, "id.txt", "hello $Id$ world\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "ident")
	if err := os.Remove(filepath.Join(root, ".gitattributes")); err != nil {
		t.Fatal(err)
	}
	snap := snapshot(t, g)
	if files := git(t, root, "ls-tree", "--name-only", snap.content.Tree); strings.Contains(files, ".gitattributes") {
		t.Fatalf("named tree holds %q, want the deleted .gitattributes left out", files)
	}
	requireBytes(t, filepath.Join(snap.dir, "id.txt"), "hello $Id$ world\n")
}

func TestMissingAttributesFileIsReadFromItsIndexedCopy(t *testing.T) {
	root, g := repo(t)
	write(t, root, ".gitattributes", "*.txt text\n")
	write(t, root, "a.txt", "x\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "attrs")
	if err := os.Remove(filepath.Join(root, ".gitattributes")); err != nil {
		t.Fatal(err)
	}
	write(t, root, "a.txt", "x\r\ny\r\n")
	tree := mustTree(t, g)
	if blob := gitRaw(t, root, "cat-file", "blob", tree+":a.txt"); blob != "x\ny\n" {
		t.Errorf("a.txt named as %q, want the indexed .gitattributes' `text` to clean it", blob)
	}
	if want := addedBlob(t, root, "a.txt"); git(t, root, "rev-parse", tree+":a.txt") != want {
		t.Errorf("a.txt named differently from `git add a.txt`'s %s", want)
	}
}

func addedBlob(t *testing.T, root, rel string) string {
	t.Helper()
	index := copyIndex(t, root)
	runIndexed(t, root, index, "add", "--", rel)
	return runIndexed(t, root, index, "rev-parse", ":"+rel)
}

func TestFailedCleanNamesGitsReason(t *testing.T) {
	root, _ := repo(t)
	write(t, root, ".gitattributes", "x.txt working-tree-encoding=NO-SUCH-ENCODING\n")
	write(t, root, "x.txt", "hi\n")
	git(t, root, "add", "-N", ".gitattributes", "x.txt")
	g := contenttree.Git{Cmdr: coreexec.Watchdog{}, Root: root}
	_, err := g.Worktree(t.Context())
	want := "git update-index exited 128: fatal: failed to encode 'x.txt' from NO-SUCH-ENCODING to UTF-8"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

const lfsPointer = "version https://git-lfs.github.com/spec/v1\n" +
	"oid sha256:4d7a214614ab2935c943f9e0ff69d22eadbb8f32b1258daaa5e2ca24d17e2393\nsize 12\n"

func TestLFSContentRunsNoGitLFSAndIsReported(t *testing.T) {
	root, _ := repo(t)
	write(t, root, ".gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n")
	write(t, root, "big.bin", lfsPointer)
	write(t, root, "kept.bin", lfsPointer)
	write(t, root, "restored.bin", lfsPointer)
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "lfs")
	head := git(t, root, "rev-parse", "HEAD^{tree}")
	write(t, root, "restored.bin", "staged\n")
	git(t, root, "add", "restored.bin")
	write(t, root, "restored.bin", lfsPointer)
	shim, markers := t.TempDir(), t.TempDir()
	write(t, shim, "git-lfs", "#!/bin/sh\ntouch '"+filepath.ToSlash(filepath.Join(markers, "git-lfs"))+"'\ncat\n")
	if err := os.Chmod(filepath.Join(shim, "git-lfs"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	git(t, root, "config", "filter.lfs.clean", "git-lfs clean -- %f")
	git(t, root, "config", "filter.lfs.smudge", "git-lfs smudge -- %f")
	git(t, root, "config", "filter.lfs.process", "git-lfs filter-process")
	git(t, root, "config", "filter.lfs.required", "true")
	write(t, root, "big.bin", "real content")
	g := contenttree.Git{Cmdr: coreexec.Runner{}, Root: root}
	tree := mustTree(t, g)
	snap := snapshot(t, g)
	if left, err := os.ReadDir(markers); err != nil || len(left) != 0 {
		t.Fatalf("git-lfs ran: markers %v (%v)", left, err)
	}
	if tree == head || snap.content.Tree != tree {
		t.Errorf("trees named %s, snapshot %s, commit %s: want the smudged content named, not the commit", tree, snap.content.Tree, head)
	}
	requireBytes(t, filepath.Join(snap.dir, "big.bin"), "real content")
	requireBytes(t, filepath.Join(snap.dir, "kept.bin"), lfsPointer)
	want := []contenttree.Filtered{{Driver: "lfs", Paths: []string{"big.bin"}}}
	if !slices.EqualFunc(snap.content.Filtered, want, equalFiltered) {
		t.Errorf("Filtered = %+v, want %+v", snap.content.Filtered, want)
	}
	cmd := exec.CommandContext(t.Context(), "git", "add", "big.bin")
	cmd.Dir = root
	cmd.WaitDelay = 10 * time.Second
	_ = cmd.Run() //nolint:errcheck // the shim speaks no filter protocol; only the marker matters
	if _, err := os.Stat(filepath.Join(markers, "git-lfs")); err != nil {
		t.Errorf("git add did not run the git-lfs shim (%v): the no-marker check proves nothing", err)
	}
}
