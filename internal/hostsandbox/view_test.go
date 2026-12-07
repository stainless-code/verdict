//go:build unix

package hostsandbox

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// must fails the test on a setup error.
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// viewHome is a resolved home holding files, each named relative to it; a name
// ending in a slash is a directory.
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

// mountsOf is the view of locations, named relative to home, and its mounts
// as one line, with home written as ~.
func mountsOf(t *testing.T, home string, own func(string) bool, locations ...string) (*View, string) {
	t.Helper()
	for i, location := range locations {
		locations[i] = filepath.Join(home, location)
	}
	view, err := NewView(locations, []string{home}, nil, own)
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

// TestViewRebuildsWhereAHiddenLocationCanAppear proves a directory holding a
// hidden location, present or not, is rebuilt from what it holds: the hidden
// entry left out, a directory on the way to another location rebuilt in turn,
// a link recreated, everything else bound back.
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

// TestViewFollowsALinkedLocation proves a location reached through a link
// rebuilds both where the link sits, so it cannot be repointed in the
// sandbox's view, and where it lands.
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

// TestViewLeavesAHiddenDirectoryWhole proves a location inside another hidden
// one does not rebuild it, which would show the rest of it, and that the
// agent's own login hides and rebuilds nothing.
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

// TestViewNeverBindsAPlannedDirectoryInAReplacedRoot proves that in a root the
// sandbox mounts over itself, a directory shown again is rebuilt rather than
// bound from the host, and so is one below a directory that is bound.
func TestViewNeverBindsAPlannedDirectoryInAReplacedRoot(t *testing.T) {
	t.Parallel()
	root := viewHome(t, "data/auth.json", "data/other", "plain/file")
	login := filepath.Join(root, "data", "auth.json")
	view, err := NewView([]string{login}, nil, []string{root}, nil)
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

// refusal is why home's view cannot be mounted, "" when it can.
func refusal(t *testing.T, home string) string {
	t.Helper()
	view, err := NewView([]string{filepath.Join(home, ".netrc")}, []string{home}, nil, nil)
	must(t, err)
	if _, err := view.Mounts(); err != nil {
		return err.Error()
	}
	return ""
}

// TestViewRefusesTooManyEntries proves a directory too full for bubblewrap
// refuses, naming it.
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

// TestViewRefusesAnUnlistableDirectory proves a directory that cannot be listed
// refuses rather than being bound from the host.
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
