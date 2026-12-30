package recordcore

import (
	"context"
	"maps"
	"slices"
	"strconv"

	"github.com/stainless-code/verdict/internal/codeplace"
	"github.com/stainless-code/verdict/internal/core"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	"github.com/stainless-code/verdict/internal/evidence"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/reviewstate"
	"github.com/stainless-code/verdict/internal/sig"
)

// The manual states the rule this file and decisions.go carry out, under
// "Closing a finding": who closes one, for which code, and which is which.

// code reads the lines of the files under review, each once.
type code struct {
	version  func(path, side string) string
	content  func(version, path string) (string, bool)
	inCommit func(state, path string) string
	index    *evidence.DiffIndex
	renames  map[string]string
	texts    map[[2]string]*codeplace.Text
	files    map[string]string
}

const fullDiff = "/full.diff"

// readCode lets the reviewed versions of a file be read through runner.
func (st *state) readCode(ctx context.Context, runner core.Commander) {
	st.code.version = func(path, side string) string {
		if side == sideLeft {
			return readcommon.BaseVersion(ctx, runner, st.repoRoot, st.dir, path)
		}
		return readcommon.FileVersion(ctx, runner, st.repoRoot, st.dir, path)
	}
	st.code.inCommit = func(state, path string) string {
		return readcommon.CommitVersion(ctx, runner, st.repoRoot, state, path)
	}
	st.code.content = func(version, path string) (string, bool) {
		return readcommon.FileContent(ctx, runner, st.repoRoot, version, path)
	}
}

func (c *code) load(dir string) {
	raw, _ := noblock.ReadFile(dir + fullDiff) //nolint:errcheck // no diff shows no lines
	c.index = evidence.IndexDiff(raw)
	c.renames, c.texts, c.files = map[string]string{}, map[[2]string]*codeplace.Text{}, map[string]string{}
	_, sections := hunks.Sections(string(raw))
	for _, section := range sections {
		if names := hunks.SectionNames(section); names.Old != "" && names.New != "" && names.Old != names.New {
			c.renames[names.Old] = names.New
		}
	}
}

// file is the version of a file under review, whichever side of the change a
// finding is on.
func (c *code) file(path string) string {
	if c.version == nil || path == "" {
		return ""
	}
	if c.files == nil {
		c.load("")
	}
	if _, read := c.files[path]; !read {
		c.files[path] = c.version(path, "")
	}
	return c.files[path]
}

// text is the file as reviewed, or on the left side as it was before. When git
// does not have it, or has another one than the diff shows, it is the lines of
// the diff alone.
func (c *code) text(path, side string) *codeplace.Text {
	if c.texts == nil {
		c.load("")
	}
	key := [2]string{path, side}
	if text := c.texts[key]; text != nil {
		return text
	}
	text := &codeplace.Text{Lines: c.shown(path, side)}
	if c.version != nil {
		text = c.whole(text, path, side)
	}
	c.texts[key] = text
	return text
}

func (c *code) whole(shown *codeplace.Text, path, side string) *codeplace.Text {
	shown.Version = c.version(path, side)
	content, ok := c.content(shown.Version, path)
	if !ok {
		return shown
	}
	if whole := codeplace.Split(content, shown.Version); whole.Shows(shown.Lines) {
		return whole
	}
	shown.Version = ""
	return shown
}

func (c *code) shown(path, side string) map[int]string {
	file, reason := c.index.File(path)
	switch {
	case file == nil || reason != "":
		return nil
	case side == sideLeft:
		return file.OldLines
	}
	return file.NewLines
}

// readPrior loads the findings of earlier reviews and settles each against the
// code that is reviewed now, before the new ones join them.
func (st *state) readPrior() error {
	prior, err := loadPrior(st.dir)
	if err != nil {
		return err
	}
	st.prior, st.found = prior, map[*jq.Obj]bool{}
	st.code.load(st.dir)
	delta := st.loadDelta()
	names := map[string]bool{}
	for _, e := range prior {
		m, ok := e.(*jq.Obj)
		if !ok {
			continue
		}
		st.proposeAgentDecision(m)
		m.Set(fieldSig, unusedName(names, entrySig(m), rowOf(m)))
		names[entrySig(m)] = true
		st.settle(m, delta)
	}
	return nil
}

func rowOf(m *jq.Obj) sig.Row {
	return panelcore.RowOf(m, entrySig(m))
}

// unusedName is name, or one made from the place when another finding has it.
func unusedName(used map[string]bool, name string, where sig.Row) string {
	for n := 0; used[name]; n++ {
		name = sig.Another(where.Words, where.Side, strconv.Itoa(where.Line), strconv.Itoa(n))
	}
	return name
}

// locate finds the finding's lines in the code under review and notes where
// they are. It reports false when they changed or cannot be told from others.
func (st *state) locate(m *jq.Obj) bool {
	path := jq.StrOf(readcommon.FieldOf(m, fieldPath))
	if path == "" {
		return false
	}
	place, found := st.placeNow(m, st.code.text(path, rowOf(m).Side))
	if found {
		m.Set(fieldPlace, core.PlaceWire(&place))
		m.Set(fieldLine, place.Line)
	}
	return found
}

// placeNow is where the finding is in text. One of an older version noted only
// its line, which counts in the version it was reported on, and a quote.
func (st *state) placeNow(m *jq.Obj, text *codeplace.Text) (codeplace.Place, bool) {
	if known := core.PlaceOf(m); known != nil {
		if place, found := known.Find(text); found || known.Whole {
			return place, found
		}
		return st.placeSinceCommit(m, known, text)
	}
	if line := rowOf(m).Line; line > 0 && st.seenAtHead(m) {
		return codeplace.At(text, line, line)
	}
	return codeplace.Quoted(text, jq.StrOf(readcommon.FieldOf(m, fieldQuote)))
}

// placeSinceCommit finds lines that were known from a diff alone, once the
// commit that was reviewed then is here to tell what was around them.
func (st *state) placeSinceCommit(m *jq.Obj, known *codeplace.Place, text *codeplace.Text) (codeplace.Place, bool) {
	then, path := core.ReviewedCodeOf(m), jq.StrOf(readcommon.FieldOf(m, fieldPath))
	if then == nil || !then.Lines || st.code.inCommit == nil || rowOf(m).Side == sideLeft {
		return codeplace.Place{}, false
	}
	version := st.code.inCommit(then.State, path)
	content, ok := st.code.content(version, path)
	if !ok {
		return codeplace.Place{}, false
	}
	place, ok := codeplace.At(codeplace.Split(content, version), known.Line-known.Span+1, known.Line)
	if !ok || place.Lines != known.Lines {
		return codeplace.Place{}, false
	}
	return place.Find(text)
}

// nameFresh gives every finding of this review the name of the earlier finding
// it repeats, or one that no other finding has.
func (st *state) nameFresh() {
	fresh := objects(st.entries)
	rows := make([]sig.Row, len(fresh))
	for i, m := range fresh {
		rows[i] = rowOf(m)
	}
	reported := sig.Names(rows)
	taken := st.matchPrior(rows)
	names := st.freeNames(rows, reported, taken)
	for i, m := range fresh {
		m.Set(fieldSig, names[reported[i]])
		if names[reported[i]] != reported[i] {
			m.Set(fieldReportedAs, reported[i])
		}
	}
	st.markUnreported(taken, reported)
}

// freeNames maps the name of each finding within its review to the one that it
// has in the store.
func (st *state) freeNames(rows []sig.Row, reported []string, taken map[sig.Row]*jq.Obj) map[string]string {
	used, names := map[string]bool{}, map[string]string{}
	for _, m := range objects(st.prior) {
		used[entrySig(m)] = true
	}
	for i, row := range rows {
		switch earlier := taken[row]; {
		case earlier != nil:
			names[reported[i]] = entrySig(earlier)
		case names[reported[i]] == "":
			names[reported[i]] = unusedName(used, reported[i], row)
			used[names[reported[i]]] = true
		}
	}
	return names
}

// markUnreported keeps an earlier finding that was not reported from being
// taken for the one that has its name in this review.
func (st *state) markUnreported(taken map[sig.Row]*jq.Obj, reported []string) {
	repeated := slices.Collect(maps.Values(taken))
	for _, m := range objects(st.prior) {
		m.Delete(fieldReportedAs)
		if !slices.Contains(repeated, m) && slices.Contains(reported, entrySig(m)) {
			m.Set(fieldReportedAs, readcommon.NotReported)
		}
	}
}

// matchPrior pairs the findings of this review with the earlier ones they
// repeat: the same words about the same lines, and then the same words about
// lines that changed since, as long as nobody closed that finding.
func (st *state) matchPrior(rows []sig.Row) map[sig.Row]*jq.Obj {
	taken := map[sig.Row]*jq.Obj{}
	free := pairOff(taken, objects(st.prior), rows, st.sameLines)
	pairOff(taken, free, rows, st.changedLines)
	return taken
}

// pairOff gives every row without an earlier finding the first free one that it
// repeats, and returns those that are still free.
func pairOff(taken map[sig.Row]*jq.Obj, free []*jq.Obj, rows []sig.Row, repeats func(*jq.Obj, sig.Row) bool) []*jq.Obj {
	for _, row := range rows {
		i := slices.IndexFunc(free, func(m *jq.Obj) bool {
			return taken[row] == nil && sameWords(m, row.Words) && repeats(m, row)
		})
		if i >= 0 {
			taken[row] = free[i]
			free = slices.Delete(free, i, i+1)
		}
	}
	return free
}

func sameWords(m *jq.Obj, words string) bool { return entrySig(m) == words || wordsNow(m) == words }

// wordsNow is what a report about the finding's file is named, which a rename
// changes.
func wordsNow(m *jq.Obj) string {
	part := func(key string) string { return sigKeyPart(readcommon.FieldOf(m, key)) }
	return sig.Finding(part(fieldPath), part("heading"), part(fieldBody))
}

func (st *state) sameLines(m *jq.Obj, row sig.Row) bool {
	path := jq.StrOf(readcommon.FieldOf(m, fieldPath))
	if st.code.file(path) == reviewstate.NoFile && wordsNow(m) != row.Words {
		return false // the file is gone, and this is about another one
	}
	at := rowOf(m)
	return at.Side == row.Side && at.Line == row.Line && (st.found[m] || row.Line == 0)
}

func (st *state) changedLines(m *jq.Obj, _ sig.Row) bool {
	return !st.found[m] && readcommon.StatusOf(m) == statusOpen
}

func objects(entries []any) []*jq.Obj {
	out := make([]*jq.Obj, 0, len(entries))
	for _, e := range entries {
		if m, ok := e.(*jq.Obj); ok && m != nil {
			out = append(out, m)
		}
	}
	return out
}

// notePlace says which lines a new finding is about.
func (st *state) notePlace(entry, finding *jq.Obj) {
	first, last, side := anchorRange(finding)
	path := jq.StrOf(readcommon.FieldOf(entry, fieldPath))
	if path == "" || first < 1 {
		st.noteReviewed(entry, false)
		return
	}
	place, ok := codeplace.At(st.code.text(path, side), first, last)
	if ok {
		entry.Set(fieldPlace, core.PlaceWire(&place))
	}
	st.noteReviewed(entry, ok)
}

// noteReviewed says which code of the finding this review read. A decision is
// about that, however long after it and whatever was fetched since.
func (st *state) noteReviewed(entry *jq.Obj, lines bool) {
	path := jq.StrOf(readcommon.FieldOf(entry, fieldPath))
	code := core.ReviewedCode{State: st.reviewed(), File: st.code.file(path), Lines: lines}
	if path == "" || code.State == "" {
		entry.Delete(fieldReviewed)
		return
	}
	entry.Set(fieldReviewed, code.Wire())
}
