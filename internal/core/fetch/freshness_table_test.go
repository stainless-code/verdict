package fetchcore

import (
	"cmp"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/reviewstate"
)

// version is what a place holds of one path.
type version byte

const (
	base     version = 'b' // the base commit's
	edited   version = 'e' // the author's edit
	stranger version = 's' // content from nowhere
)

// shapes are the kinds of change git can record. An empty string is no file.
var shapes = map[string]map[version]string{
	"text":    {base: "file one\n", edited: "file two\n", stranger: "file six\n"},
	"new":     {base: "", edited: "file two\n", stranger: "file six\n"},
	"deleted": {base: "file one\n", edited: "", stranger: "file six\n"},
	"mode":    {base: "file one\n", edited: "exec one\n", stranger: "exec six\n"},
	"binary":  {base: "file \x00one", edited: "file \x00two", stranger: "file \x00six"},
	"link":    {base: "link one", edited: "link two", stranger: "link six"},
}

// row is one path and what each place holds of it, at the fetch and later.
type row struct {
	shape                      string
	selected                   bool
	indexThen, treeThen        version
	headNow, indexNow, treeNow version
}

func (r *row) path() string {
	dir := "left-out"
	if r.selected {
		dir = "selected"
	}
	return dir + "/" + r.shape + "-" + string([]byte{
		byte(r.indexThen), byte(r.treeThen), byte(r.headNow), byte(r.indexNow), byte(r.treeNow),
	})
}

func hostShapes() []string {
	names := slices.Sorted(maps.Keys(shapes))
	if runtime.GOOS == "windows" {
		return slices.DeleteFunc(names, func(shape string) bool { return shape == "mode" || shape == "link" })
	}
	return names
}

func everyRow() []*row {
	all := []version{base, edited, stranger}
	var out []*row
	for _, shape := range hostShapes() {
		for code := range 2 * 3 * 2 * 3 * 3 * 3 {
			r := &row{shape: shape}
			next := func(n int) int { digit := code % n; code /= n; return digit }
			r.selected = next(2) == 1
			r.treeThen = all[next(2)]
			r.indexThen, r.headNow, r.indexNow, r.treeNow = all[next(3)], all[next(3)], all[next(3)], all[next(3)]
			out = append(out, r)
		}
	}
	return out
}

// The oracle: the rule in the words of reviewstate's package comment, over plain
// content. "" is no file.

func (r *row) content(v version) string { return shapes[r.shape][v] }

// seen is what git sees of a path in the working tree. It overlooks a file that
// the index does not list, unless somebody names it.
func (r *row) seen(index, tree version, named bool) string {
	if r.content(index) == "" && !named {
		return ""
	}
	return r.content(tree)
}

func (r *row) scanned(kind string) bool {
	return kind == modeScan && r.selected && r.shape != "link" && r.content(r.treeThen) != ""
}

// read is what the review read of the path, and whether it read the path.
func (r *row) read(kind string) (content string, ok bool) {
	switch kind {
	case modeStaged:
		return r.content(r.indexThen), r.selected
	case modeScan:
		return r.content(r.treeThen), r.scanned(kind)
	}
	return r.seen(r.indexThen, r.treeThen, false), r.selected
}

func (r *row) counts(kind string, gate bool) bool {
	read, ok := r.read(kind)
	origin := r.content(base)
	allowed := func(v version) bool { return r.content(v) == origin || ok && r.content(v) == read }
	index := allowed(r.indexNow) || !gate && r.content(r.indexNow) == r.content(r.indexThen)
	return allowed(r.headNow) && index && r.stillThere(kind, read != origin && ok)
}

// stillThere asks whether the place the review read holds what it held.
func (r *row) stillThere(kind string, edit bool) bool {
	if kind == modeStaged {
		return !edit || r.content(r.indexNow) != r.content(base)
	}
	return r.sameTree(kind)
}

func (r *row) sameTree(kind string) bool {
	then := r.seen(r.indexThen, r.treeThen, r.scanned(kind))
	named := then != "" && then != r.content(base)
	return r.seen(r.indexNow, r.treeNow, named) == then
}

func TestReviewCountsForItsStateAlone(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{modeWorktree, modeStaged, modeScan} {
		t.Run(kind, func(t *testing.T) { t.Parallel(); checkTable(t, kind, everyRow()) })
	}
}

func checkTable(t *testing.T, kind string, rows []*row) {
	t.Helper()
	in, _ := newCheckout(t)
	fill := func(pick func(*row) version) {
		for _, r := range rows {
			writeContent(t, in.at(r.path()), r.content(pick(r)))
		}
	}
	fill(func(*row) version { return base })
	in.steps(t, []string{"add", "-A"}, []string{"commit", "-qm", "base"})
	fill(func(r *row) version { return r.indexThen })
	in.steps(t, []string{"add", "-A"})
	fill(func(r *row) version { return r.treeThen })
	bundle, err := in.fetchLocal(t, in.flagsOf(kind))
	if err != nil {
		t.Fatal(err)
	}
	fill(func(r *row) version { return r.headNow })
	in.steps(t, []string{"add", "-A"}, []string{"commit", "-qm", "later"})
	fill(func(r *row) version { return r.indexNow })
	in.steps(t, []string{"add", "-A"})
	fill(func(r *row) version { return r.treeNow })
	for _, gate := range []bool{false, true} {
		got := in.refusedPaths(t, bundle, reviewstate.Rule{Staged: kind == modeStaged, Gate: gate})
		reportRows(t, kind, gate, rows, got)
	}
}

func (in checkout) flagsOf(kind string) *LocalFlags {
	switch kind {
	case modeStaged:
		return &LocalFlags{Staged: true, Paths: []string{"selected"}}
	case modeScan:
		return &LocalFlags{Scan: []string{in.at("selected")}}
	}
	return &LocalFlags{Paths: []string{"selected"}}
}

func (in checkout) refusedPaths(t *testing.T, bundle string, rule reviewstate.Rule) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(bundle, reviewstate.File))
	if err != nil {
		t.Fatal(err)
	}
	var want reviewstate.State
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	origin := readcommon.JSONStr(filepath.Join(bundle, "source.json"), "base_sha")
	problems, err := reviewstate.Git{Cmdr: coreexec.Runner{}, Root: in.dir}.Check(t.Context(), origin, &want, rule)
	if err != nil {
		t.Fatal(err)
	}
	refused := map[string]bool{}
	for _, problem := range problems {
		refused[problem.Path] = true
	}
	return refused
}

func reportRows(t *testing.T, kind string, gate bool, rows []*row, refused map[string]bool) {
	t.Helper()
	counted := 0
	for _, r := range rows {
		want := r.counts(kind, gate)
		if want {
			counted++
		}
		if refused[r.path()] == want {
			t.Errorf("gate %v: %s counts = %v, want %v", gate, r.path(), !want, want)
		}
		delete(refused, r.path())
	}
	if len(refused) > 0 || counted == 0 || counted == len(rows) {
		t.Errorf("gate %v: %d of %d rows count, and these are outside the table: %q",
			gate, counted, len(rows), slices.Collect(maps.Keys(refused)))
	}
}

// writeContent puts one content on disk. Every text of a shape has one size, so
// only its bytes or its time can tell an edit.
func writeContent(t *testing.T, path, content string) {
	t.Helper()
	target, link := strings.CutPrefix(content, "link ")
	err := cmp.Or(os.RemoveAll(path), os.MkdirAll(filepath.Dir(path), 0o750))
	switch {
	case content == "":
	case link:
		err = cmp.Or(err, os.Symlink(target, path))
	case strings.HasPrefix(content, "exec "):
		err = cmp.Or(err, os.WriteFile(path, []byte(content), 0o600), os.Chmod(path, 0o755))
	default:
		err = cmp.Or(err, os.WriteFile(path, []byte(content), 0o600))
	}
	if err != nil {
		t.Fatal(err)
	}
}
