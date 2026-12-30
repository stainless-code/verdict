package fetchcore

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/exclude"
)

// The names a file can have on either side of a change, and whether that name
// withholds it: by the secrets built in, or by the team's `team b/` folder.
var changedNames = []struct {
	name     string
	withheld bool
}{
	{name: "notes.txt"},
	{name: "plan b/notes.txt"},
	{name: "a b/c b/notes.txt"},
	{name: "h\u00e9 b/notes.txt"},
	{name: ".env", withheld: true},
	{name: "plan b/.env", withheld: true},
	{name: "a b/c b/.env", withheld: true},
	{name: "h\u00e9 b/.env", withheld: true},
	{name: "team b/notes.txt", withheld: true},
}

// movedFile is one file under two of the names, below a folder of its own.
type movedFile struct {
	old, new, how string
	withheld      bool
}

func (f *movedFile) key(i int) string { return fmt.Sprintf("KEY-%s-%d-", f.how, i) }

func (f *movedFile) before(i int) string {
	var body strings.Builder
	for line := range 8 {
		fmt.Fprintf(&body, "%s%d\n", f.key(i), line)
	}
	return body.String()
}

// movedFiles crosses the names, each pair as a move, a move with an edit and a
// copy with an edit.
func movedFiles() []movedFile {
	var out []movedFile
	for _, from := range changedNames {
		for _, to := range changedNames {
			for _, how := range []string{"moved", "moved and edited", "copied"} {
				dir := fmt.Sprintf("d%d/", len(out))
				out = append(out, movedFile{old: dir + from.name, new: dir + "to/" + to.name, how: how, withheld: from.withheld || to.withheld})
			}
		}
	}
	return out
}

// moveFiles commits each file under its old name, and leaves it staged under
// the new one.
func moveFiles(t *testing.T, git gitFunc, files []movedFile) {
	t.Helper()
	mustWrite(t, ".gitignore", ".verdict/state/\n")
	mustMkdir(t, ".verdict")
	mustWrite(t, ".verdict/ignore", "**/team b/**\n")
	for i := range files {
		mustMkdir(t, filepath.Dir(files[i].old))
		mustWrite(t, files[i].old, files[i].before(i))
	}
	gitSteps(t, git, []string{"add", "-A"}, []string{"commit", "-qm", "base"}, []string{"switch", "-qc", "work"})
	for i := range files {
		files[i].change(t, i)
	}
	gitSteps(t, git, []string{"add", "-A"})
}

func (f *movedFile) change(t *testing.T, i int) {
	t.Helper()
	body := f.before(i)
	if f.how != "copied" {
		if err := os.Remove(f.old); err != nil {
			t.Fatal(err)
		}
	}
	if f.how != "moved" {
		body += f.key(i) + "new\n"
	}
	mustMkdir(t, filepath.Dir(f.new))
	mustWrite(t, f.new, body)
}

// A file is withheld by its old name and by its new one, whatever its folders
// are called, and no file of the bundle shows a line of it. full.raw.diff is
// the input of the filter, and holds everything.
func TestAChangedNameNeverShowsAWithheldFile(t *testing.T) {
	git, _ := scratchRepo(t)
	files := movedFiles()
	moveFiles(t, git, files)
	raw, err := git("-c", "diff.renameLimit=0", "diff", "--cached", "-M", "-C", "--find-copies-harder")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := exclude.ParseIgnore([]byte("**/team b/**\n"), "ignore")
	if err != nil {
		t.Fatal(err)
	}
	filtered, _ := excludedDiff(raw+"\n", exclude.Defaults(), rules, nil)
	for i := range files {
		requireShownAsNamed(t, &files[i], i, "a diff that names copies", filtered)
	}
	requireBundleHides(t, files, &LocalFlags{ChunkFlag: true})
	requireBundleHides(t, files, &LocalFlags{Staged: true, ChunkFlag: true})
	gitSteps(t, git, []string{"commit", "-qm", "work"})
	requireBundleHides(t, files, &LocalFlags{RangeSpec: "main..HEAD", ChunkFlag: true})
}

// requireShownAsNamed wants the new line of an edited file, unless a name of it
// withholds the file.
func requireShownAsNamed(t *testing.T, f *movedFile, i int, where, text string) {
	t.Helper()
	if got, want := strings.Contains(text, f.key(i)), !f.withheld && f.how != "moved"; got != want {
		t.Errorf("%s shows %s, %s as %s: %t, want %t", where, f.old, f.how, f.new, got, want)
	}
}

// requireBundleHides leaves the copies out: git does not name them in the diff
// of a fetch, where a copy reads like any new file.
func requireBundleHides(t *testing.T, files []movedFile, flags *LocalFlags) {
	t.Helper()
	bundle, err := fetchLocal(t, flags)
	if err != nil {
		t.Fatalf("%+v: %v", flags, err)
	}
	shown := bundleText(t, bundle)
	for i := range files {
		if files[i].how != "copied" {
			requireShownAsNamed(t, &files[i], i, fmt.Sprintf("%+v", flags), shown)
		}
	}
}

func bundleText(t *testing.T, bundle string) string {
	t.Helper()
	var text strings.Builder
	err := filepath.WalkDir(bundle, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() != "full.raw.diff" {
			text.WriteString(mustRead(t, path))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return text.String()
}

// A host that sends the names apart from the text gets a header that says where
// each of them ends.
func TestAHostsRenameIsWithheldByBothNames(t *testing.T) {
	const line = "KEY-of-the-host"
	for _, from := range changedNames {
		for _, to := range changedNames {
			raw := gitlabCompareDiff([]any{map[string]any{
				"old_path": from.name, "new_path": to.name, "renamed_file": from.name != to.name, "diff": "@@ -1 +1 @@\n-old\n+" + line + "\n",
			}})
			filtered, _ := excludedDiff(raw, exclude.Defaults(), []exclude.Rule{{ID: "ignore:1", Pattern: "team b/*"}}, nil)
			if got, want := strings.Contains(filtered, line), !from.withheld && !to.withheld; got != want {
				t.Errorf("%s to %s is shown: %t, want %t", from.name, to.name, got, want)
			}
		}
	}
}

// Where nothing settles the names, each one the header may mean withholds.
func TestAnUnsettledNameWithholds(t *testing.T) {
	for header, want := range map[string]bool{
		"diff --git a/.env b/plan b/notes.txt":            true,
		"diff --git a/plan b/notes.txt b/x b/.env":        true,
		"diff --git a/plan b/notes.txt b/x b/other.txt":   false,
		"diff --git a/team b/notes.txt b/team b/other.md": true,
	} {
		_, receipt := excludedDiff(header+"\n@@ -1 +1 @@\n-a\n+b\n", exclude.Defaults(), []exclude.Rule{{ID: "ignore:1", Pattern: "team b/*"}}, nil)
		if got := len(receipt.Excluded) == 1; got != want {
			t.Errorf("%s is withheld: %t, want %t", header, got, want)
		}
	}
}
