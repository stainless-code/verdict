package recordcore_test

import (
	"fmt"
	"math/rand/v2" //nolint:depguard // walks that can be repeated, no secret
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit"
)

const (
	walks      = 30
	walkRounds = 7
	walkOpen   = "open"
)

// Random walks through the life of a finding: edits, fetches, reviews that
// report it or keep silent, and a person who closes it. After every review the
// store is held against the rules. A walk knows what became of each line, and
// nothing of how verdict finds it. Every walk has a file of its own, and all of
// them go through one repository, so one review serves them all.
//
//   - A decision never covers code that the review recorded before it did not
//     read, or that is not the same any more.
//   - Nobody has to give one twice while its code is the same: the finding's
//     line, or for `addressed`, and for a line that was gone already, the file.
func TestADecisionHoldsForItsCodeAndNoOther(t *testing.T) {
	t.Parallel()
	for _, base := range []string{"", "main"} {
		t.Run("base "+base, func(t *testing.T) {
			t.Parallel()
			p := &party{t: t, repo: ruleRepo(testkit.Folder(t)), base: base}
			p.start()
			for range walkRounds {
				p.round()
			}
		})
	}
}

// party is all the walks through one repository. With a base they are commits,
// and otherwise uncommitted work.
type party struct {
	t     *testing.T
	repo  ruleRepo
	base  string
	walks []*walk
}

func (p *party) each(visit func(w *walk)) {
	for _, w := range p.walks {
		if !w.over {
			visit(w)
		}
	}
}

func (p *party) start() {
	p.repo.git(p.t, "init", "-q", "-b", "main")
	for seed := range uint64(walks) {
		w := &walk{t: p.t, repo: p.repo, name: fmt.Sprintf("walk%d.txt", seed), rng: rand.New(rand.NewPCG(seed, 1))}
		for _, text := range []string{"a", "b", "", "c", "danger()", "d", "", "a", "e", "f"} {
			w.now = append(w.now, w.line(text))
		}
		w.flagged, w.text, w.known, w.reports = w.now[4].id, w.now[4].text, true, true
		p.walks = append(p.walks, w)
		p.repo.write(p.t, w.name, "one\n")
	}
	p.repo.git(p.t, "add", "-A")
	p.repo.git(p.t, "commit", "-qm", "base")
	p.repo.git(p.t, "switch", "-qc", "work")
	p.fetch()
	p.record()
}

// round is an edit, a fetch and a review, and a person may decide between any
// two of them. Sometimes there is one more fetch that nobody reviews.
func (p *party) round() {
	for range 2 {
		p.each((*walk).maybeDecide)
		p.each((*walk).maybeEdit)
		p.fetch()
		p.each((*walk).maybeDecide)
	}
	p.each(func(w *walk) { w.reports = w.rng.IntN(2) == 0 })
	p.record()
}

func (p *party) fetch() {
	p.each(func(w *walk) {
		p.repo.write(p.t, w.name, w.now.String())
		w.fetched = w.now
		w.notef("fetched")
	})
	if p.base != "" {
		p.repo.git(p.t, "add", "-A", "--", "*.txt")
		p.repo.git(p.t, "commit", "-q", "--allow-empty", "-m", "work")
	}
	p.repo.fetch(p.t, p.base)
}

func (p *party) record() {
	var findings []string
	p.each(func(w *walk) {
		if at := w.lineToReport(); at >= 0 {
			findings = append(findings, ruleFinding(w.name, at+1, "important"))
		}
	})
	p.repo.record(p.t, findings, nil)
	stored := map[string][]map[string]any{}
	for _, entry := range p.repo.stored(p.t, ruleSlug) {
		stored[fmt.Sprint(entry["path"])] = append(stored[fmt.Sprint(entry["path"])], entry)
	}
	p.each(func(w *walk) { w.reviewed(stored[w.name]) })
}

// walkLine has a name of its own, which no copy or edited line shares.
type walkLine struct {
	text string
	id   int
}

type walkText []walkLine

type walk struct { //nolint:govet // read top down: who, what, and where
	t       *testing.T
	rng     *rand.Rand
	decided *walkDecision
	repo    ruleRepo
	name    string
	log     []string
	entries []map[string]any
	// now is the file, fetched and recorded what those two saw last.
	now, fetched, recorded walkText
	// flagged is the finding's line and text what it says, and edited is what
	// that line was turned into.
	text            string
	flagged, edited int
	ids, edits      int
	// known says that nothing left a doubt where the line is.
	known, reports, over bool
}

type walkDecision struct {
	file  string
	lines bool
}

func (x walkText) String() string {
	var b strings.Builder
	for _, line := range x {
		b.WriteString(line.text + "\n")
	}
	return b.String()
}

func (x walkText) at(id int) int {
	return slices.IndexFunc(x, func(line walkLine) bool { return line.id == id })
}

func (x walkText) count(text string) (n int) {
	for _, line := range x {
		if line.text == text {
			n++
		}
	}
	return n
}

func (w *walk) line(text string) walkLine {
	w.ids++
	return walkLine{text: text, id: w.ids}
}

func (w *walk) maybeEdit() {
	edits := []func(){
		w.editElsewhere, w.editElsewhere, w.editElsewhere, w.editLine, w.copyBlock, w.deleteLine, func() {}, func() {},
	}
	edits[w.rng.IntN(len(edits))]()
}

func (w *walk) notef(format string, args ...any) { w.log = append(w.log, fmt.Sprintf(format, args...)) }

func (w *walk) editElsewhere() {
	at := w.rng.IntN(len(w.now) + 1)
	text := []string{"a", "b", "", "}", fmt.Sprint("new ", w.ids)}[w.rng.IntN(5)]
	w.now = slices.Insert(slices.Clone(w.now), at, w.line(text))
	w.edits++
	w.notef("put %q before line %d", text, at+1)
}

func (w *walk) editLine() {
	at := w.now.at(w.flagged)
	if at < 0 {
		return
	}
	w.now = slices.Clone(w.now)
	w.now[at] = w.line(fmt.Sprintf("danger(%d)", w.ids))
	w.edited = w.now[at].id
	w.edits++
	w.notef("edited the line, %d", at+1)
}

func (w *walk) deleteLine() {
	if at := w.now.at(w.flagged); at >= 0 && w.rng.IntN(2) == 0 {
		w.now = slices.Delete(slices.Clone(w.now), at, at+1)
		w.edits++
		w.notef("deleted the line, %d", at+1)
	}
}

// copyBlock puts a copy of the finding's line, with some lines around it,
// somewhere else.
func (w *walk) copyBlock() {
	at := w.now.at(w.flagged)
	if at < 0 || len(w.now) > 80 {
		return
	}
	first, last := max(0, at-w.rng.IntN(6)), min(len(w.now)-1, at+w.rng.IntN(6))
	var block walkText
	for _, line := range w.now[first : last+1] {
		block = append(block, w.line(line.text))
	}
	to := w.rng.IntN(len(w.now) + 1)
	w.now = slices.Insert(slices.Clone(w.now), to, block...)
	w.edits++
	w.notef("copied lines %d to %d before line %d", first+1, last+1, to+1)
}

// lineToReport is the finding's line, or what became of it, and -1 when the
// reviewer keeps silent.
func (w *walk) lineToReport() int {
	at := w.fetched.at(w.flagged)
	if at < 0 {
		at = w.fetched.at(w.edited)
	}
	if !w.reports {
		return -1
	}
	return at
}

func (w *walk) maybeDecide() {
	if w.entries[0]["status"] != walkOpen || w.rng.IntN(3) != 0 {
		return
	}
	status := []string{"addressed", "false-positive", "wont-fix", "deferred"}[w.rng.IntN(4)]
	decideRule(w.t, w.repo.read(), fmt.Sprint(w.entries[0]["sig"]), status)
	w.entries[0]["status"] = status
	w.decided = &walkDecision{file: w.recorded.String(), lines: status != "addressed" && w.recorded.at(w.flagged) >= 0}
	w.notef("decided %s", status)
}

// reviewed holds what the store has of the walk against the rules.
func (w *walk) reviewed(entries []map[string]any) {
	w.t.Helper()
	at := w.lineToReport()
	w.entries = entries
	w.notef("recorded, reported at line %d", at+1)
	closed := !slices.ContainsFunc(entries, func(e map[string]any) bool { return e["status"] == walkOpen })
	switch {
	case w.decided == nil && closed:
		w.fail("nobody decided, and nothing is open")
	case w.decided != nil && closed && !w.mayHold():
		w.fail("a decision covers code it was not made for")
	case w.decided != nil && !closed && w.mustHold():
		w.fail("a decision has to be given again for the same code")
	}
	w.follow(at)
	w.recorded, w.edits = w.fetched, 0
	// Another finding with the same words has a life of its own.
	w.over = w.over || len(entries) > 1
}

// follow keeps to the finding's line: the one it was reported on, or the one
// that the store names, which has to read the same.
func (w *walk) follow(reported int) {
	sure := w.known && w.sureOfLine()
	if w.entries[0]["status"] == walkOpen {
		w.decided = nil
	}
	if w.decided == nil && reported >= 0 {
		w.flagged, w.text, w.known = w.fetched[reported].id, w.fetched[reported].text, true
		return
	}
	w.known = false
	if code, ok := w.entries[0]["reviewed"].(map[string]any); ok && code["lines"] == true {
		w.goTo(w.fetched[w.storedLine()], sure)
	}
}

func (w *walk) goTo(line walkLine, sure bool) {
	if line.text != w.text {
		w.fail("the store names a line that is not the finding's")
	}
	w.known = sure || line.id != w.flagged
	w.flagged = line.id
}

func (w *walk) storedLine() int {
	line, _ := w.entries[0]["line"].(float64) //nolint:errcheck // 0 is no line and fails the walk
	return int(line) - 1
}

// sureOfLine: there are few edits, or no other line reads the same. A copy of
// all that is above or below the line cannot be told from the first one at all.
func (w *walk) sureOfLine() bool {
	at := w.recorded.at(w.flagged)
	if at < 0 || w.fetched.at(w.flagged) < 0 {
		return false
	}
	if w.twins(at) > 1 {
		return false
	}
	text := w.recorded[at].text
	return w.edits <= 1 || w.recorded.count(text) == 1 && w.fetched.count(text) == 1
}

// twins counts the lines with all that was above or below the finding's.
func (w *walk) twins(at int) (n int) {
	above, below := w.recorded[:at+1].String(), w.recorded[at:].String()
	for i := range w.fetched {
		if w.fetched[:i+1].String() == above || w.fetched[i:].String() == below {
			n++
		}
	}
	return n
}

func (w *walk) fail(why string) {
	w.t.Helper()
	w.over = true
	w.t.Errorf("%s: %s\n%s\nreviewed before:\n%s\nreviewed now:\n%s\n%v", w.name, why, strings.Join(w.log, "\n"), w.recorded, w.fetched, w.entries)
}

// mustHold: the code is the same, and there is no doubt which it is.
// A finding whose line was gone when somebody decided about it is another one
// once a review reports it on a line: nobody was asked about that one.
func (w *walk) mustHold() bool {
	if w.decided.file == w.fetched.String() {
		return w.known || w.lineToReport() < 0
	}
	return w.decided.lines && w.known && w.sureOfLine()
}

// mayHold: the line that the store names reads as the finding's did, and it is
// the only one, or the next lines above or below it read the same as well.
func (w *walk) mayHold() bool {
	if w.decided.file == w.fetched.String() {
		return true
	}
	at, line := w.recorded.at(w.flagged), w.storedLine()
	if !w.decided.lines || at < 0 || line < 0 || line >= len(w.fetched) || w.fetched[line].text != w.recorded[at].text {
		return false
	}
	text := w.recorded[at].text
	return w.recorded.count(text) == 1 && w.fetched.count(text) == 1 ||
		alikeNear(w.recorded, w.fetched, at, line, -1) || alikeNear(w.recorded, w.fetched, at, line, 1)
}

// alikeNear compares the next three lines with text in one direction.
func alikeNear(a, b walkText, i, j, step int) bool {
	return slices.Equal(a.near(i, step), b.near(j, step))
}

func (x walkText) near(i, step int) []string {
	var out []string
	for n := i + step; n >= 0 && n < len(x) && len(out) < 3; n += step {
		if x[n].text != "" {
			out = append(out, x[n].text)
		}
	}
	return out
}
