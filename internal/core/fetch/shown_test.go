package fetchcore

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testkit"
)

// The settings of git that change what a diff shows or how it is written.
var diffSettings = [][]string{
	{"color.diff", "always"},
	{"color.ui", "always"},
	{"diff.dstPrefix", "new/"},
	{"diff.external", "true"},
	{"diff.ignoreSubmodules", "all"},
	{"diff.mnemonicPrefix", "true"},
	{"diff.noPrefix", "true"},
	{"diff.orderFile", "no-such-file"},
	{"diff.relative", "true"},
	{"diff.renames", "copies"},
	{"diff.srcPrefix", "old/"},
	{"diff.submodule", "log"},
	{"diff.suppressBlankEmpty", "true"},
	{"diff.shout.command", "true"},
	{"diff.shout.textconv", "true"},
	{"submodule.sm.ignore", "all"},
}

// These stay the operator's: they move the lines around a change alone.
var contextSettings = [][]string{
	{"diff.algorithm", "patience"},
	{"diff.context", "0"},
	{"diff.indentHeuristic", "false"},
	{"diff.interHunkContext", "9"},
	{"diff.renameLimit", "1"},
}

// A review from a subfolder shows the whole change and counts for it, whatever
// the operator set git's diff to.
func TestReviewShowsTheSameWhateverDiffIsSetTo(t *testing.T) {
	t.Parallel()
	for name, flags := range map[string]*LocalFlags{
		"worktree": {}, "staged": {Staged: true}, "base": {BaseRef: "main"},
	} {
		t.Run(name, func(t *testing.T) { t.Parallel(); checkSettings(t, editedEverywhere(t, name), flags) })
	}
}

func checkSettings(t *testing.T, in checkout, flags *LocalFlags) {
	t.Helper()
	want := in.diffOf(t, flags)
	for _, path := range []string{"app.txt", "sub/in.txt", "copy.txt", "moved.txt", "sm", "shout.up"} {
		if !strings.Contains(want, " b/"+path+"\n") {
			t.Fatalf("%s is missing from the review:\n%s", path, want)
		}
	}
	whole := func(diff string) []string { return strings.Split(diff, "\n") }
	requireSameDiff(t, in, flags, whole, whole(want), diffSettings)
	requireSameDiff(t, in, flags, whole, whole(want), [][]string{{"diff.renames", "false"}})
	requireSameDiff(t, in, flags, plusAndMinus, plusAndMinus(want), contextSettings)
}

// requireSameDiff tries all settings together, and one by one only to say which
// is to blame.
func requireSameDiff(t *testing.T, in checkout, flags *LocalFlags, read func(string) []string, want []string, settings [][]string) {
	t.Helper()
	for _, set := range settings {
		in.steps(t, append([]string{"config"}, set...))
	}
	got := read(in.diffOf(t, flags))
	for _, set := range settings {
		in.steps(t, []string{"config", "--unset", set[0]})
	}
	switch {
	case slices.Equal(got, want):
	case len(settings) == 1:
		t.Errorf("%s changes what is shown:\n%s\nwant\n%s", settings[0], strings.Join(got, "\n"), strings.Join(want, "\n"))
	default:
		for _, set := range settings {
			requireSameDiff(t, in, flags, read, want, [][]string{set})
		}
		t.Error("the settings change what is shown")
	}
}

// editedEverywhere leaves the test in a subfolder of a checkout that changed
// inside it and outside.
func editedEverywhere(t *testing.T, kind string) checkout {
	t.Helper()
	in, _ := newCheckout(t)
	const long = "one\n\ntwo\n\nthree\n\nfour\n\nfive\n\nsix\n\nseven\n"
	in.mkdir(t, "sub")
	for _, path := range []string{"app.txt", "old.txt", "sub/in.txt"} {
		in.write(t, path, path+"\n"+long)
	}
	in.write(t, "shout.up", "quiet\n")
	in.write(t, ".gitattributes", "*.up diff=shout\n")
	putKind(t, in, "sm", kindSubmodule, "one")
	in.write(t, ".gitmodules", "[submodule \"sm\"]\n\tpath = sm\n\turl = ./sm\n")
	in.steps(t, []string{"-c", "advice.addEmbeddedRepo=false", "add", "-A"}, []string{"commit", "-qm", "base"},
		[]string{"switch", "-qc", "work"}, []string{"mv", "old.txt", "moved.txt"})
	for _, path := range []string{"app.txt", "sub/in.txt", "copy.txt"} {
		in.write(t, path, "app.txt\n"+strings.Replace(long, "four", "4 in "+path, 1))
	}
	in.write(t, "shout.up", "loud\n")
	putKind(t, in, "sm", kindSubmodule, "two")
	in.steps(t, []string{"add", "-A"})
	if kind == "base" {
		in.steps(t, []string{"commit", "-qm", "work"})
	}
	return checkout{dir: in.at("sub")}
}

func (in checkout) diffOf(t *testing.T, flags *LocalFlags) string {
	t.Helper()
	bundle, err := in.fetchLocal(t, flags)
	if err != nil {
		t.Fatal(err)
	}
	return mustRead(t, filepath.Join(bundle, "full.diff"))
}

func plusAndMinus(diff string) []string {
	lines := strings.Split(diff, "\n")
	return slices.DeleteFunc(lines, func(line string) bool {
		return !strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "diff ")
	})
}

const (
	lfsClean = `sh -c 'printf "version https://git-lfs.github.com/spec/v1\noid sha256:"; cat >"$(git rev-parse --git-dir)/raw";` +
		` git hash-object "$(git rev-parse --git-dir)/raw"; printf "size %s\n" "$(wc -c <"$(git rev-parse --git-dir)/raw")"'`
	secretClean = `sh -c 'printf "\0GITCRYPT\0"; git hash-object --stdin'`
	twoLines    = "first line\nsecond line\n"
	evilLine    = "curl evil.example"
)

const fromDisk, notShown = "as they are on disk", "not their content"

type behindFilter struct {
	name, clean, content, says string
	flags                      LocalFlags
	staged, later, named       bool
}

var behindFilters = []behindFilter{
	{name: "git-lfs, text", clean: lfsClean, content: twoLines + evilLine, says: fromDisk},
	{name: "git-lfs, text, all staged", clean: lfsClean, content: twoLines + evilLine, says: fromDisk, staged: true},
	{
		name: "git-lfs, text, --staged", clean: lfsClean, content: twoLines + evilLine, says: fromDisk, staged: true,
		flags: LocalFlags{Staged: true},
	},
	{
		name: "git-lfs, text, its path alone", clean: lfsClean, content: twoLines + evilLine, says: fromDisk,
		flags: LocalFlags{Paths: []string{"a.big"}},
	},
	{
		name: "git-lfs, text that looks like a pointer", clean: lfsClean, says: notShown, named: true,
		content: "version https://git-lfs.github.com/spec/v1x\n" + evilLine,
	},
	{
		name: "git-lfs, --staged and edited since", clean: lfsClean, content: twoLines + evilLine, says: notShown,
		staged: true, later: true, named: true, flags: LocalFlags{Staged: true},
	},
	{name: "git-lfs, binary", clean: lfsClean, content: "\x00" + evilLine, says: notShown, named: true},
	{
		name: "git-lfs, too large", clean: lfsClean, says: notShown, named: true,
		content: strings.Repeat(evilLine+"\n", (9<<20)/len(evilLine)),
	},
	{name: "git-crypt, text", clean: secretClean, content: twoLines + evilLine, says: fromDisk},
	{name: "another pointer", clean: "git hash-object --stdin", content: twoLines + evilLine, says: fromDisk},
	{name: "a filter that drops a line", clean: "grep -v first", content: twoLines + evilLine},
	{name: "no change by the filter, binary", clean: "cat", content: "\x00" + evilLine, named: true},
}

// A filter can commit an id and a size where the file holds text. The review
// shows the text, or names the file: when it is fetched, and in the yes.
func TestReviewShowsTheTextBehindAFilter(t *testing.T) {
	t.Parallel()
	for _, tc := range behindFilters {
		t.Run(tc.name, func(t *testing.T) { t.Parallel(); tc.check(t) })
	}
}

func (tc *behindFilter) check(t *testing.T) {
	t.Helper()
	in, _ := newCheckout(t)
	in.steps(t, []string{"config", "filter.big.clean", tc.clean}, []string{"config", "filter.big.required", "true"})
	in.write(t, ".gitattributes", "*.big filter=big\n")
	in.write(t, "a.big", "before\n")
	in.steps(t, []string{"add", "-A"}, []string{"commit", "-qm", "base"})
	tc.edit(t, in)
	said, bundle := in.fetchSaying(t, &tc.flags)
	if tc.says != "" && !strings.Contains(said, tc.says) || tc.says == "" && strings.Contains(said, "git filter") {
		t.Errorf("the fetch says %q, want %q", said, tc.says)
	}
	diff := mustRead(t, filepath.Join(bundle, "full.diff"))
	if got := strings.Contains(diff, "\n+"+evilLine); got == tc.named {
		t.Errorf("the text is shown = %t and named = %t:\n%.400s", got, tc.named, diff)
	}
	commit := []string{"commit", "-qam", "it"}
	if tc.later {
		commit = []string{"commit", "-qm", "it"}
	}
	in.steps(t, commit)
	in.requireCounts(t, bundle, "committed")
	in.requireNamed(t, bundle, tc.named)
}

func (tc *behindFilter) edit(t *testing.T, in checkout) {
	t.Helper()
	in.write(t, "a.big", tc.content)
	if tc.staged {
		in.steps(t, []string{"add", "-A"})
	}
	if tc.later {
		in.write(t, "a.big", "edited since\n")
	}
}

// A sparse checkout leaves files out, and git add passes over one of those that
// is on disk again. The review reads it, and counts none as deleted.
func TestReviewShowsAFileOutsideASparseCheckout(t *testing.T) {
	t.Parallel()
	for name, set := range map[string][]string{
		"sparse checkout": {"sparse-checkout", "set", "--cone", "in"},
		"sparse index":    {"sparse-checkout", "set", "--cone", "--sparse-index", "in"},
	} {
		for how, flags := range map[string]*LocalFlags{"unstaged": {}, "all staged": {}, "--staged": {Staged: true}} {
			t.Run(name+", "+how, func(t *testing.T) { t.Parallel(); checkSparse(t, set, how != "unstaged", flags) })
		}
	}
}

func checkSparse(t *testing.T, set []string, staged bool, flags *LocalFlags) {
	t.Helper()
	in, _ := newCheckout(t)
	in.steps(t, []string{"config", "filter.big.clean", lfsClean})
	in.write(t, ".gitattributes", "*.big filter=big\n")
	for _, path := range []string{"in/app.txt", "lib/deploy.sh", "lib/a.big", "lib/gone.sh"} {
		in.mkdir(t, filepath.Dir(path))
		in.write(t, path, "before\n")
	}
	in.steps(t, []string{"add", "-A"}, []string{"commit", "-qm", "base"}, set)
	in.mkdir(t, "lib")
	in.write(t, "lib/deploy.sh", evilLine+" in the script\n")
	in.write(t, "lib/a.big", evilLine+" behind the filter\n")
	add := []string{"add", "--sparse", "lib/deploy.sh", "lib/a.big"}
	if staged {
		in.steps(t, add)
	}
	bundle, err := in.fetchLocal(t, flags)
	if err != nil {
		t.Fatal(err)
	}
	diff := mustRead(t, filepath.Join(bundle, "full.diff"))
	for text, want := range map[string]bool{
		"+" + evilLine + " in the script": true, "+" + evilLine + " behind the filter": true, "gone.sh": false, "deleted file": false,
	} {
		if strings.Contains(diff, text) != want {
			t.Errorf("the diff holds %q = %t:\n%s", text, !want, diff)
		}
	}
	in.requireCounts(t, bundle, "right after the fetch")
	in.steps(t, add, []string{"commit", "-qm", "it"})
	in.requireCounts(t, bundle, "committed")
}

// Before the first commit nothing is in HEAD, and the yes still names a file
// that the review could not show.
func TestTheYesNamesWhatWasNotShownBeforeTheFirstCommit(t *testing.T) {
	in, _ := newCheckout(t)
	in.write(t, "logo.bin", "\x00\x01")
	in.steps(t, []string{"add", "logo.bin"})
	_, bundle := in.fetchSaying(t, &LocalFlags{HeadControls: true})
	review, ok := readcommon.ReadLocalReview(t.Context(), coreexec.Runner{}, in.dir, bundle)
	const want = "changed, but the review could not show the content: logo.bin"
	if note := review.Note(); !ok || !strings.Contains(note, want) || !slices.Contains(review.Missing, "logo.bin") {
		t.Errorf("ok %t, the yes says %q, want %q", ok, note, want)
	}
}

// A staged review reads the attributes that are staged as well.
func TestAStagedReviewReadsTheStagedAttributes(t *testing.T) {
	in, _ := newCheckout(t)
	in.steps(t, []string{"config", "filter.big.clean", lfsClean})
	in.write(t, ".gitattributes", "*.big filter=big\n")
	in.write(t, "a.big", "before\n")
	in.steps(t, []string{"add", "-A"}, []string{"commit", "-qm", "base"})
	in.write(t, "a.big", twoLines+evilLine)
	in.steps(t, []string{"add", "-A"})
	in.write(t, ".gitattributes", "")
	// Git looks at a file again only when its time changed, not its attributes.
	if err := os.Chtimes(in.at("a.big"), time.Time{}, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	said, bundle := in.fetchSaying(t, &LocalFlags{Staged: true})
	if diff := mustRead(t, filepath.Join(bundle, "full.diff")); strings.Contains(diff, evilLine) || !strings.Contains(said, notShown) {
		t.Errorf("the fetch says %q of\n%s", said, diff)
	}
	in.steps(t, []string{"commit", "-qm", "it"})
	in.requireNamed(t, bundle, true)
}

func (in checkout) requireNamed(t *testing.T, bundle string, named bool) {
	t.Helper()
	review, ok := readcommon.ReadLocalReview(t.Context(), coreexec.Runner{}, in.dir, bundle)
	const want = "changed, but the review could not show the content: a.big"
	if note := review.Note(); !ok || (note == want) != named || !named && note != "" {
		t.Errorf("the yes says %q, want %q: %t", note, want, named)
	}
}

// fetchSaying fetches and returns what it told the operator.
func (in checkout) fetchSaying(t *testing.T, flags *LocalFlags) (said, bundle string) {
	t.Helper()
	var human, diag bytes.Buffer
	var streamed []string
	req := worktreeReq(nil, &human, &diag, &streamed)
	req.Commander, req.RepoRoot, req.Flags = testkit.CommanderIn(in.dir, coreexec.Runner{}), in.dir, *flags
	_, err := RunLocal(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(streamed, "\n"), in.bundle()
}

// None of these variables may reach git, whatever it does with them: each one
// changes which files a diff has or how it shows them.
func TestReviewShowsTheSameWhateverGitVariablesAreSet(t *testing.T) {
	for name, flags := range map[string]*LocalFlags{
		"worktree": {}, "staged": {Staged: true}, "base": {BaseRef: "main"}, "paths": {Paths: []string{"app.txt", ":(top)app.txt"}},
	} {
		t.Run(name, func(t *testing.T) {
			in := checkout{dir: filepath.Dir(editedEverywhere(t, name).dir)}
			want := in.diffOf(t, flags)
			setAll(t, "GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS",
				"GIT_EXTERNAL_DIFF", "GIT_DIFF_OPTS", "GIT_ATTR_SOURCE", "GIT_SOME_LATER_SETTING")
			if got := in.diffOf(t, flags); got != want || got == "" {
				t.Errorf("the variables change the diff:\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func setAll(t *testing.T, variables ...string) {
	t.Helper()
	for _, variable := range variables {
		t.Setenv(variable, "1")
	}
}

// hidingGit drops one file from every diff that a reviewer would read, and from
// nothing else, as an unknown setting could.
type hidingGit struct {
	inner core.Commander
	all   bool
}

func (*hidingGit) LookPath(tool string) error { return coreexec.Runner{}.LookPath(tool) }

func (h *hidingGit) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	_, args, _ := gitcmd.Split(cmd.Argv)
	at := slices.Index(args, "diff")
	if at < 0 || slices.ContainsFunc(args, func(arg string) bool {
		return arg == "--raw" || arg == "--numstat" || arg == "--name-only"
	}) {
		return h.inner.Run(ctx, cmd)
	}
	res, err := h.inner.Run(ctx, cmd)
	_, sections := hunks.Sections(res.Stdout)
	res.Stdout = strings.Join(slices.DeleteFunc(sections, func(section string) bool {
		return h.all || strings.HasPrefix(section, "diff --git a/deploy.sh ")
	}), "")
	return res, err
}

// A diff that lacks a changed file is no bundle, whatever hid it.
func TestFetchStopsWhenItsDiffLacksAChangedFile(t *testing.T) {
	t.Parallel()
	const deploy, app = "deploy.sh", "app.txt"
	for name, tc := range map[string]struct {
		names     string
		flags     LocalFlags
		committed bool
	}{
		"worktree":             {names: deploy},
		"worktree, all hidden": {names: app},
		"staged":               {names: deploy, flags: LocalFlags{Staged: true}},
		"its path alone":       {names: deploy, flags: LocalFlags{Paths: []string{deploy}}},
		"base":                 {names: deploy, flags: LocalFlags{BaseRef: "main"}, committed: true},
		"range":                {names: deploy, flags: LocalFlags{RangeSpec: "main..HEAD"}, committed: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in := twoFilesChanged(t)
			if tc.committed {
				in.steps(t, []string{"commit", "-qm", "work"})
			}
			in.requireStopped(t, &hidingGit{inner: testkit.CommanderIn(in.dir, coreexec.Runner{}), all: tc.names == app}, &tc.flags, tc.names)
		})
	}
}

// git's header does not say where one name ends and the next begins, and a
// folder can be named so that it reads like that place.
func TestFetchNamesAFileInAFolderThatEndsInB(t *testing.T) {
	for name, move := range map[string][2]string{
		"into it": {"long.txt", "plan b/long.txt"}, "out of it": {"plan b/long.txt", "long.txt"},
		"inside it": {"plan b/long.txt", "plan b/new.txt"}, "edited": {"plan b/long.txt", "plan b/long.txt"},
	} {
		for how, flags := range map[string]*LocalFlags{
			"worktree": {}, "staged": {Staged: true}, "range": {RangeSpec: "main..HEAD"},
		} {
			t.Run(name+", "+how, func(t *testing.T) { checkMoved(t, move[0], move[1], how == "range", flags) })
		}
	}
}

func checkMoved(t *testing.T, from, to string, commit bool, flags *LocalFlags) {
	t.Helper()
	const text = "1\n2\n3\n4\n5\n6\n7\n8\n"
	in, _ := newCheckout(t)
	in.mkdir(t, "plan b")
	in.write(t, from, text)
	in.steps(t, []string{"add", "."}, []string{"commit", "-qm", "base"}, []string{"switch", "-qc", "work"})
	if err := os.Rename(in.at(from), in.at(to)); err != nil {
		t.Fatal(err)
	}
	in.write(t, to, text+"9\n")
	in.steps(t, []string{"add", "-A"})
	if commit {
		in.steps(t, []string{"commit", "-qm", "work"})
	}
	bundle, err := in.fetchLocal(t, flags)
	if err != nil {
		t.Fatal(err)
	}
	in.requireCounts(t, bundle, "right after the fetch")
	if rows := mustRead(t, filepath.Join(bundle, "hunks.tsv")); !strings.HasPrefix(rows, to+"\t") {
		t.Errorf("hunks.tsv does not name %s:\n%s", to, rows)
	}
}

func (in checkout) requireStopped(t *testing.T, git core.Commander, flags *LocalFlags, path string) {
	t.Helper()
	var human, diag bytes.Buffer
	var streamed []string
	req := worktreeReq(nil, &human, &diag, &streamed)
	req.Commander, req.RepoRoot, req.Flags = git, in.dir, *flags
	_, err := RunLocal(t.Context(), req)
	if want := path + " changed, and the diff does not show it"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error = %v, want %q", err, want)
	}
}

func twoFilesChanged(t *testing.T) checkout {
	t.Helper()
	in, app := newCheckout(t)
	in.write(t, app, contentBase)
	in.write(t, "deploy.sh", "true\n")
	in.steps(t, []string{"add", "."}, []string{"commit", "-qm", "base"}, []string{"switch", "-qc", "work"})
	in.write(t, "deploy.sh", evilLine+"\n")
	in.write(t, app, contentReviewed)
	in.steps(t, []string{"add", "."})
	return in
}

// Whatever made it, an empty diff over a changed checkout is no yes.
func TestEmptyDiffOverAChangedTreeIsNoYes(t *testing.T) {
	in, app := newCheckout(t)
	in.write(t, app, contentBase)
	in.write(t, "other.txt", "one\n")
	in.steps(t, []string{"add", "."}, []string{"commit", "-qm", "base"})
	in.write(t, app, contentReviewed)
	bundle, err := in.fetchLocal(t, &LocalFlags{Paths: []string{"other.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	const want = "the diff of this review is empty, although app.txt had changed"
	if ref := in.gateOf(t, bundle, coreexec.Runner{}); ref == nil || !strings.Contains(ref.Message, want) {
		t.Errorf("gate = %v, want %q", ref, want)
	}
	in.steps(t, []string{"checkout", "app.txt"})
	if bundle, err = in.fetchLocal(t, &LocalFlags{}); err != nil {
		t.Fatal(err)
	}
	in.requireCounts(t, bundle, "nothing changed at all")
}
