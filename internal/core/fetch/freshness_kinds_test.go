package fetchcore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/hunks"
)

const (
	kindFile      = "file"
	kindLink      = "link"
	kindSubmodule = "submodule"
	kindMissing   = "missing"
)

var pathKinds = []string{kindFile, kindLink, kindSubmodule, kindMissing}

// Every kind of path becomes every other kind, all in one repository. The
// review counts for a commit exactly when its diff shows what the commit holds,
// at every path. The answer comes from the text of the diff alone, so nothing
// that the diff leaves out can count as read.
func TestReviewCountsForWhatItsDiffShows(t *testing.T) {
	t.Parallel()
	for name, configure := range map[string][]string{
		"as git is set up":          nil,
		"diff.ignoreSubmodules=all": {"config", "diff.ignoreSubmodules", "all"},
		"ignore=all in .gitmodules": {"config", "-f", ".gitmodules", "submodule.kept.ignore", "all"},
	} {
		for _, staged := range []string{"new files known", "all staged"} {
			t.Run(name+", "+staged, func(t *testing.T) { t.Parallel(); checkEveryKind(t, configure, staged == "all staged") })
		}
	}
}

func checkEveryKind(t *testing.T, configure []string, staged bool) {
	t.Helper()
	in := everyKind(t, configure)
	// -f, because git add skips a submodule that is set to be ignored.
	all := []string{"add", "-A", "-f", "--", ":(glob)*-*", ".gitmodules"}
	add := []string{"add", "-N", "."}
	if staged {
		add = all
	}
	in.steps(t, add)
	bundle, err := in.fetchLocal(t, &LocalFlags{})
	if err != nil {
		t.Fatal(err)
	}
	in.steps(t, all, []string{"commit", "-qm", "all of it"})
	unshown := unshownPaths(t, in, bundle)
	if gate := in.gateOf(t, bundle, coreexec.Runner{}); gate != nil || len(unshown) > 0 {
		t.Errorf("gate = %v, and the diff does not show %q", gate, unshown)
	}
}

func everyKind(t *testing.T, configure []string) checkout {
	t.Helper()
	in, _ := newCheckout(t)
	in.write(t, ".gitmodules", "[submodule \"kept\"]\n\tpath = submodule-submodule\n\turl = ./kept\n")
	forEveryPair(func(path, from, _ string) { putKind(t, in, path, from, "one") })
	in.steps(t, []string{"-c", "advice.addEmbeddedRepo=false", "add", "-A"}, []string{"commit", "-qm", "base"})
	forEveryPair(func(path, _, to string) { putKind(t, in, path, to, "two") })
	if configure != nil {
		in.steps(t, configure)
	}
	return in
}

func forEveryPair(visit func(path, from, to string)) {
	for _, from := range pathKinds {
		for _, to := range pathKinds {
			visit(from+"-"+to, from, to)
		}
	}
}

func pathExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// putKind makes path a new thing of that kind.
func putKind(t *testing.T, in checkout, path, kind, content string) {
	t.Helper()
	if kind != kindSubmodule || !pathExists(in.at(path+"/.git")) {
		if err := os.RemoveAll(in.at(path)); err != nil {
			t.Fatal(err)
		}
	}
	switch kind {
	case kindFile:
		in.write(t, path, content+" in "+path+"\n")
	case kindLink:
		if err := os.Symlink(content+"-"+path, in.at(path)); err != nil {
			t.Fatal(err)
		}
	case kindSubmodule:
		in.steps(t, []string{"init", "-q", path}, []string{
			"-C", path, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", content,
		})
	}
}

// unshownPaths lists where HEAD changes something that the diff does not show.
func unshownPaths(t *testing.T, in checkout, bundle string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(bundle, "full.diff"))
	if err != nil {
		t.Fatal(err)
	}
	shown := map[string]string{}
	_, sections := hunks.Sections(string(raw))
	for _, section := range sections {
		_, body, _ := strings.Cut(section, "\n")
		path := hunks.SectionNames(section).New
		_, ids, _ := strings.Cut(body, "index ")
		ids, _, _ = strings.Cut(ids, "\n")
		_, id, _ := strings.Cut(strings.Fields(ids + " ")[0], "..")
		shown[path] = id
	}
	changed, err := in.git(t, "diff", "--raw", "--no-abbrev", "--no-renames", "--ignore-submodules=none", "HEAD~1", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for line := range strings.Lines(changed) {
		meta, path, _ := strings.Cut(strings.TrimSpace(line), "\t")
		id := strings.Fields(meta)[3]
		if got := shown[path]; got == "" || !strings.HasPrefix(id, got) {
			out = append(out, path)
		}
	}
	return out
}

// What git commits can differ from the file on disk, and verdict's own folder
// can hold tracked files. The review shows what a commit would take either way.
func TestReviewShowsWhatGitWouldCommit(t *testing.T) {
	for name, tc := range map[string]struct {
		setup, edit func(t *testing.T, in checkout)
		want        string
	}{
		"a filter that adds a line": {
			setup: func(t *testing.T, in checkout) { t.Helper(); in.write(t, ".gitattributes", "*.txt filter=adds\n") },
			edit: func(t *testing.T, in checkout) {
				t.Helper()
				in.steps(t, []string{"config", "filter.adds.clean", "cat; echo from the filter"})
				in.write(t, "app.txt", contentReviewed)
			},
			want: "+from the filter",
		},
		"a tracked file under .verdict/loop": {
			setup: func(t *testing.T, in checkout) {
				t.Helper()
				in.mkdir(t, ".verdict/loop")
				in.write(t, ".verdict/loop/run.sh", "true\n")
				in.steps(t, []string{"add", "-f", ".verdict/loop/run.sh"})
			},
			edit: func(t *testing.T, in checkout) { t.Helper(); in.write(t, ".verdict/loop/run.sh", "false\n") },
			want: "+false",
		},
		"a commit in a submodule of a submodule": {
			setup: func(t *testing.T, in checkout) {
				t.Helper()
				putKind(t, in, "sub", kindSubmodule, "one")
				putKind(t, in, "sub/inner", kindSubmodule, "one")
				in.steps(t, inSubmodule("add", "inner"), inSubmodule("commit", "-qm", "inner"))
			},
			edit: func(t *testing.T, in checkout) {
				t.Helper()
				putKind(t, in, "sub/inner", kindSubmodule, "two")
				in.steps(t, inSubmodule("commit", "-qam", "inner moved"))
			},
			want: "+Subproject commit",
		},
	} {
		t.Run(name, func(t *testing.T) { checkShown(t, tc.setup, tc.edit, tc.want) })
	}
}

func checkShown(t *testing.T, setup, edit func(*testing.T, checkout), want string) {
	t.Helper()
	in, app := newCheckout(t)
	in.write(t, app, contentBase)
	in.steps(t, []string{"add", "app.txt"}, []string{"commit", "-qm", "first"})
	setup(t, in)
	in.steps(t, []string{"-c", "advice.addEmbeddedRepo=false", "add", "-A"}, []string{"commit", "-q", "--allow-empty", "-m", "base"})
	edit(t, in)
	bundle, err := in.fetchLocal(t, &LocalFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if diff := mustRead(t, filepath.Join(bundle, "full.diff")); !strings.Contains(diff, "\n"+want) {
		t.Errorf("the review does not show %q:\n%s", want, diff)
	}
	in.steps(t, []string{"commit", "-qam", "both"})
	in.requireCounts(t, bundle, "committed")
}

func inSubmodule(args ...string) []string {
	return append([]string{"-C", "sub", "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "advice.addEmbeddedRepo=false"}, args...)
}

func (in checkout) mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(in.at(path), 0o700); err != nil {
		t.Fatal(err)
	}
}
