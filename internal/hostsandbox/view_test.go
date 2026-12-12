//go:build unix

package hostsandbox

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func viewHome(t *testing.T, files ...string) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		path := filepath.Join(home, name)
		if strings.HasSuffix(name, "/") {
			must(t, os.MkdirAll(path, 0o700))
			continue
		}
		must(t, os.MkdirAll(filepath.Dir(path), 0o700))
		must(t, os.WriteFile(path, nil, 0o600))
	}
	return home
}

func fixed(string) bool { return false }

func mountsOf(t *testing.T, home string, own func(string) bool, locations ...string) (*View, string) {
	t.Helper()
	for i, location := range locations {
		locations[i] = filepath.Join(home, location)
	}
	view, err := newView(locations, []string{home}, nil, own, fixed)
	if err != nil {
		t.Fatal(err)
	}
	mounts, err := view.Mounts()
	if err != nil {
		t.Fatal(err)
	}
	return view, short(home, mounts)
}

func short(home string, argv []string) string {
	return strings.ReplaceAll(strings.Join(argv, " "), home, "~")
}

func TestViewRebuildsWhereAHiddenLocationCanAppear(t *testing.T) {
	t.Parallel()
	home := viewHome(t, ".netrc", ".config/git/config", "projects/", "notes")
	if err := os.Symlink("notes", filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	view, got := mountsOf(t, home, nil, ".netrc", ".config/gcloud", ".aws", "absent/deeper/token")
	want := "--tmpfs ~ " +
		"--dir ~/.config --ro-bind-try ~/.config/git ~/.config/git " +
		"--symlink notes ~/link " +
		"--ro-bind-try ~/notes ~/notes " +
		"--ro-bind-try ~/projects ~/projects"
	if got != want {
		t.Errorf("mounts =\n%s\nwant\n%s", got, want)
	}
	if got := short(home, view.Remounts(nil)); got != "--remount-ro ~" {
		t.Errorf("remounts = %q", got)
	}
	if got := view.Remounts([]string{home}); got != nil {
		t.Errorf("remounts under a writable bind = %q, want none", got)
	}
}

func TestViewFollowsALinkedLocation(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "dotfiles/", "store/keep")
	if err := os.Symlink("../store/aws", filepath.Join(home, "dotfiles", "aws")); err != nil {
		t.Fatal(err)
	}
	_, got := mountsOf(t, home, nil, "dotfiles/aws/credentials")
	for _, part := range []string{
		"--symlink ../store/aws ~/dotfiles/aws",
		"--dir ~/store --ro-bind-try ~/store/keep ~/store/keep",
	} {
		if !strings.Contains(got, part) {
			t.Errorf("mounts lack %q:\n%s", part, got)
		}
	}
}

func TestViewLeavesAHiddenDirectoryWhole(t *testing.T) {
	t.Parallel()
	home := viewHome(t, ".ssh/id", ".ssh/config", "login")
	_, got := mountsOf(t, home, nil, ".ssh", ".ssh/id")
	if want := "--tmpfs ~ --ro-bind-try ~/login ~/login"; got != want {
		t.Errorf("mounts = %q, want %q", got, want)
	}
	own := filepath.Join(home, "login")
	if _, got := mountsOf(t, home, func(path string) bool { return path == own }, "login"); got != "" {
		t.Errorf("mounts for the agent's own login = %q, want none", got)
	}
}

func TestViewNeverBindsAPlannedDirectoryInAReplacedRoot(t *testing.T) {
	t.Parallel()
	root := viewHome(t, "data/auth.json", "data/other", "plain/file")
	login := filepath.Join(root, "data", "auth.json")
	view, err := newView([]string{login}, nil, []string{root}, nil, fixed)
	if err != nil {
		t.Fatal(err)
	}
	if mounts, err := view.Mounts(); err != nil || mounts != nil {
		t.Fatalf("mounts = %q, %v; want none in a replaced root", mounts, err)
	}
	data := "--tmpfs ~/data --ro-bind-try ~/data/other ~/data/other"
	for path, want := range map[string]string{
		"data":  data,
		"plain": "--ro-bind ~/plain ~/plain",
		".":     "--ro-bind ~ ~ " + data,
	} {
		got, err := view.ReadOnly(filepath.Join(root, path))
		if err != nil || short(root, got) != want {
			t.Errorf("ReadOnly(%s) = %q, %v; want %q", path, short(root, got), err, want)
		}
	}
}

func refusal(t *testing.T, home string) string {
	t.Helper()
	view, err := newView([]string{filepath.Join(home, ".netrc")}, []string{home}, nil, nil, fixed)
	must(t, err)
	if _, err := view.Mounts(); err != nil {
		return err.Error()
	}
	return ""
}

func TestViewRefusesTooManyEntries(t *testing.T) {
	t.Parallel()
	full := viewHome(t)
	for i := range maxViewEntries {
		must(t, os.WriteFile(filepath.Join(full, strconv.Itoa(i)), nil, 0o600))
	}
	if got := refusal(t, full); got != "" {
		t.Errorf("at the limit: %s", got)
	}
	must(t, os.WriteFile(filepath.Join(full, "one-more"), nil, 0o600))
	want := "move files out of " + full + " (" + strconv.Itoa(maxViewEntries+1) + " entries)"
	if got := refusal(t, full); !strings.Contains(got, want) {
		t.Errorf("over the limit = %q, want %q", got, want)
	}
}

func TestViewRefusesAnUnlistableDirectory(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root lists any directory")
	}
	closed := viewHome(t, "file")
	must(t, os.Chmod(closed, 0o300))
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) }) //nolint:errcheck // best effort: the temp directory's removal
	got := refusal(t, closed)
	if !strings.Contains(got, "cannot list it") || !strings.Contains(got, "make it readable") {
		t.Errorf("unlistable = %q", got)
	}
}

func TestViewRefusesAnotherNameOfAHiddenFile(t *testing.T) {
	t.Parallel()
	for _, hidden := range []string{".netrc", ".ssh/id"} {
		home := viewHome(t, hidden, "plain")
		must(t, os.Link(filepath.Join(home, "plain"), filepath.Join(home, "plain-too")))
		locations := []string{filepath.Join(home, ".netrc"), filepath.Join(home, ".ssh")}
		view, err := newView(locations, []string{home}, nil, nil, fixed)
		must(t, err)
		if _, err := view.Mounts(); err != nil {
			t.Fatalf("a hard link to nothing hidden: %v", err)
		}
		alias := filepath.Join(home, "alias")
		must(t, os.Link(filepath.Join(home, hidden), alias))
		view, err = newView(locations, []string{home}, nil, nil, fixed)
		must(t, err)
		mounts, err := view.Mounts()
		want := alias + " is a hard link to the credential file " + filepath.Join(home, hidden)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("mounts = %q, %v; want a refusal naming %q", mounts, err, want)
		}
	}
}

func TestViewMatchesALocationSpelledAnotherWay(t *testing.T) {
	t.Parallel()
	home := viewHome(t, ".ssh/id", ".netrc", "notes")
	if _, err := os.Lstat(filepath.Join(home, ".SSH")); err != nil {
		t.Skip("this filesystem tells letter cases apart")
	}
	view, mounts := mountsOf(t, home, nil, ".SSH", ".NETRC")
	if strings.Contains(mounts, ".ssh") || strings.Contains(mounts, ".netrc") {
		t.Errorf("mounts show a hidden location under the disk's spelling:\n%s", mounts)
	}
	if !strings.Contains(mounts, "notes") {
		t.Errorf("mounts lost an ordinary entry:\n%s", mounts)
	}
	if got, ok := view.Holds(filepath.Join(home, ".ssh")); !ok {
		t.Errorf("Holds of the disk's spelling = %q, %v", got, ok)
	}
	if got, ok := view.Covering(filepath.Join(home, ".ssh", "id")); !ok {
		t.Errorf("Covering below the disk's spelling = %q, %v", got, ok)
	}
}

func TestViewReadOnlyNeverBindsALinkIntoARebuiltDirectory(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "store/keep", ".ssh/id")
	must(t, os.Symlink("store", filepath.Join(home, "settings")))
	must(t, os.Symlink(".ssh/id", filepath.Join(home, "setting")))
	view, _ := mountsOf(t, home, nil, "store/token", ".ssh")
	for _, link := range []string{"settings", "setting"} {
		if got, err := view.ReadOnly(filepath.Join(home, link)); err != nil || got != nil {
			t.Errorf("ReadOnly(%s) = %q, %v; want no bind", link, short(home, got), err)
		}
	}
}

func TestViewCountsADirectoryOnce(t *testing.T) {
	t.Parallel()
	root := viewHome(t, "meta/state/keep")
	for i := range maxViewEntries / 2 {
		must(t, os.WriteFile(filepath.Join(root, "meta", "state", strconv.Itoa(i)), nil, 0o600))
	}
	view, err := newView([]string{filepath.Join(root, "meta", "state", "gh")}, nil, nil, nil, fixed)
	must(t, err)
	_, err = view.Mounts()
	must(t, err)
	if got, err := view.ReadOnly(filepath.Join(root, "meta")); err != nil || got != nil {
		t.Errorf("ReadOnly(meta) = %d arguments, %v; want none", len(got), err)
	}
}

func TestViewRefusesTooManyArgumentBytes(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("d", 200)
	home := viewHome(t, long+"/"+long+"/"+long+"/")
	deep := filepath.Join(home, long, long, long)
	for i := range maxViewEntries / 2 {
		must(t, os.WriteFile(filepath.Join(deep, strconv.Itoa(i)+long), nil, 0o600))
	}
	view, err := newView([]string{filepath.Join(deep, "token")}, nil, nil, nil, fixed)
	must(t, err)
	_, err = view.Mounts()
	if err == nil || !strings.Contains(err.Error(), "bytes of arguments") || !strings.Contains(err.Error(), deep) {
		t.Errorf("mounts = %v, want a refusal naming the bytes and %s", err, deep)
	}
}

func TestViewNamesWhatABindWouldShow(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "work/", "other/", "store/gh/")
	must(t, os.Symlink("../store/gh", filepath.Join(home, "work", "gh")))
	view, _ := mountsOf(t, home, nil, "work/gh")
	for dir, want := range map[string]string{
		".": "store/gh", "store": "store/gh", "work": "work/gh", "other": "", "store/gh/deeper": "",
	} {
		got, ok := view.Holds(filepath.Join(home, dir))
		if (want != "") != ok || ok && got != filepath.Join(home, want) {
			t.Errorf("Holds(%s) = %q, %v; want %q", dir, got, ok, want)
		}
	}
	if got, ok := view.Covering(filepath.Join(home, "store", "gh", "deeper")); !ok {
		t.Errorf("Covering below a hidden directory = %q, %v", got, ok)
	}
}
