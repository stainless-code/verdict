package dashboard

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/query"
	"github.com/stainless-code/verdict/internal/golden"
	"github.com/stainless-code/verdict/internal/jq"
)

func frame(src source, tb tab, w, h int, cs charset) string {
	return compose(&frameState{snap: mustLoad(src), tab: tb}, w, h, look{pal: &paletteMono, cs: cs}).lines()
}

func TestViewGoldens(t *testing.T) {
	t.Parallel()
	golden.Check(t, "overview-80x24", frame(partialFixture(), tabOverview, minCols, minRows, charsetUnicode))
	golden.Check(t, "queue-80x24", frame(partialFixture(), tabQueue, minCols, minRows, charsetUnicode))
	golden.Check(t, "overview-complete-100x30", frame(completeFixture(), tabOverview, 100, 30, charsetUnicode))
	golden.Check(t, "queue-ascii-80x24", frame(completeFixture(), tabQueue, minCols, minRows, charsetASCII))
}

func TestFrameCarriesNoStrangerEscape(t *testing.T) {
	t.Parallel()
	for tb := range tabCount {
		st := tabState(t, tb, hostileState)
		poison(st)
		checkFrameInert(t, tb, compose(st, 120, 30, look{pal: &paletteMono, cs: charsetUnicode}).lines())
	}
	if got := frame(partialFixture(), tabQueue, 120, 30, charsetUnicode); !strings.Contains(got, "acme/api [2Jforged") {
		t.Fatalf("queue frame lost the flattened repo text:\n%s", got)
	}
}

const hostile = "\x1b]52;c;eA==\x07\u009b2J\x1b[2J\r\t\u2028\u202e\u2066end"

const bidiControls = "\u061c\u200e\u200f\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069"

func hostileState(st *frameState) {
	st.target, st.baseline = target{root: "a1b2c3d4e5f6", bundle: "4232"}, "4301"
}

func poison(st *frameState) {
	st.snap.roots[0].path += hostile
	for i := range st.snap.rows {
		st.snap.rows[i].bundle += hostile
		st.snap.rows[i].model += hostile
	}
	switch st.tab {
	case tabDetail:
		st.detail.repo, st.detail.head = hostile, hostile
		st.detail.items[0].body += hostile
		st.detail.items[0].locator += hostile
	case tabDiff:
		st.diff.lanes[0].lane += hostile
		st.diff.files[0].path += hostile
		st.diff.files[0].hunks[0].header += hostile
		st.diff.files[0].hunks[0].lines[0].text += hostile
	case tabCompare:
		st.cmp.baseline += hostile
		st.cmp.buckets[0][0].claim += hostile
		st.cmp.buckets[0][0].path += hostile
	case tabCost:
		poisonTable(st.cost)
	case tabPrecision:
		poisonTable(st.prec)
	default:
	}
}

func poisonTable(tbl *tableData) {
	tbl.by, tbl.note = hostile, hostile
	tbl.rows[0][0] += hostile
}

func checkFrameInert(t *testing.T, tb tab, frame string) {
	t.Helper()
	for _, r := range frame {
		if r != '\n' && (core.IsLineBreak(r) || strings.ContainsRune(bidiControls, r)) {
			t.Fatalf("tab %d frame carries control %U:\n%q", tb, r, frame)
		}
	}
}

func TestQueueOverflowCountsTheRest(t *testing.T) {
	t.Parallel()
	snap := mustLoad(partialFixture())
	for len(snap.rows) < 40 {
		snap.rows = append(snap.rows, snap.rows[0])
	}
	lines := strings.Split(compose(&frameState{snap: snap, tab: tabQueue}, minCols, minRows,
		look{pal: &paletteMono, cs: charsetUnicode}).lines(), "\n")
	const lastBody = minRows - footerRows - 1
	if got := strings.TrimSpace(lines[lastBody]); got != "… 24 more" {
		t.Fatalf("last body row = %q, want %q", got, "… 24 more")
	}
	if !strings.HasPrefix(lines[lastBody+1], "────") {
		t.Fatalf("row under the body = %q, want the footer rule", lines[lastBody+1])
	}
}

func TestComposingFrame(t *testing.T) {
	t.Parallel()
	lines := strings.Split(compose(&frameState{live: true}, minCols, minRows,
		look{pal: &paletteMono, cs: charsetUnicode}).lines(), "\n")
	if got := lines[bodyTop]; got != " composing…" {
		t.Fatalf("body = %q, want the composing marker", got)
	}
	if got := lines[minRows-1]; got != " 1-7 tabs  Enter queue  r refresh  ? help  q quit" {
		t.Fatalf("key row = %q", got)
	}
}

func TestTextOverAWideRuneMendsBothHalves(t *testing.T) {
	t.Parallel()
	g := newGrid(minCols, 2)
	g.text(0, 0, 10, "日本語", rolePlain, charsetUnicode)
	g.text(1, 0, 10, "x", rolePlain, charsetUnicode)
	g.text(0, 1, 10, "日本語", rolePlain, charsetUnicode)
	g.text(0, 1, 10, "abc", rolePlain, charsetUnicode)
	if got, want := g.lines(), " x本語\nabc 語\n"; got != want {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

func TestTextKeepsCombiningMarks(t *testing.T) {
	t.Parallel()
	g := newGrid(minCols, minRows)
	g.text(2, 1, 20, "cafe\u0301 ok", rolePlain, charsetUnicode)
	g.text(2, 2, 20, "\u0301orphan", rolePlain, charsetUnicode)
	if got := strings.Split(g.lines(), "\n")[1:3]; got[0] != "  cafe\u0301 ok" || got[1] != "  orphan" {
		t.Fatalf("rows = %q, want the accent kept on e and the orphan mark dropped", got)
	}
	var out strings.Builder
	p := &painter{out: &out, pal: &paletteMono}
	if err := p.paint(g); err != nil {
		t.Fatal(err)
	}
	scr := newScreen(minCols, minRows)
	scr.replay(t, []byte(out.String()))
	scr.matches(t, g, &paletteMono)
}

func TestOverviewLabelsStoreErrors(t *testing.T) {
	t.Parallel()
	src := partialFixture()
	errs, _ := src.bundles.Data.Get("errors")
	list, ok := errs.([]any)
	if !ok {
		t.Fatalf("fixture errors = %T, want []any", errs)
	}
	src.bundles.Data.Set("errors", append(list, jq.NewObj(
		"root", "a1b2c3d4e5f6", "bundle", "", "code", "corrupt-store", "message", "state is not a directory")))
	got := frame(src, tabOverview, 100, minRows, charsetUnicode)
	for _, want := range []string{"   ! store a1b2c3d4e5f6  corrupt-store  state is not a directory", "1 refused bundle  1 store error"} {
		if !strings.Contains(got, want) {
			t.Fatalf("frame lacks %q:\n%s", want, got)
		}
	}
}

func TestTextCapsCombiningMarksAtTwo(t *testing.T) {
	t.Parallel()
	g := newGrid(minCols, minRows)
	g.text(2, 1, 20, "á̂ two", rolePlain, charsetUnicode)
	g.text(2, 2, 20, "á̂̃ three", rolePlain, charsetUnicode)
	got := strings.Split(g.lines(), "\n")[1:3]
	if got[0] != "  á̂ two" || got[1] != "  á̂ three" {
		t.Fatalf("rows = %q, want both marks kept and the third dropped", got)
	}
}

func TestFrameTextFoldsBidiControls(t *testing.T) {
	t.Parallel()
	g := newGrid(minCols, 2)
	g.text(0, 0, minCols, "a\u202eb\u202cc\u2066d\u2069e\u200ef\u061cg", rolePlain, charsetUnicode)
	if got := g.lines(); !strings.Contains(got, "a b c d e f g") || strings.ContainsAny(got, "\u202e\u202c\u2066\u2069\u200e\u061c") {
		t.Fatalf("frame = %q; want the bidi controls folded to spaces", got)
	}
}

func tabState(t *testing.T, tb tab, mutate func(st *frameState)) *frameState {
	t.Helper()
	src := partialFixture()
	st := &frameState{tab: tb}
	if mutate != nil {
		mutate(st)
	}
	res := runJob(t.Context(), src, pickTarget(st))
	if res.snap == nil {
		t.Fatalf("compose failed: %v", res.err)
	}
	st.snap = filterRepo(res.snap, st.repo)
	installView(st, &res.want, res.view, res.err)
	return st
}

func tabFrame(t *testing.T, tb tab, w, h int, mutate func(st *frameState)) string {
	t.Helper()
	return compose(tabState(t, tb, mutate), w, h, look{pal: &paletteMono, cs: charsetUnicode}).lines()
}

func TestTabGoldens(t *testing.T) {
	t.Parallel()
	golden.Check(t, "detail-80x24", tabFrame(t, tabDetail, minCols, minRows, nil))
	golden.Check(t, "diff-80x24", tabFrame(t, tabDiff, minCols, minRows, nil))
	golden.Check(t, "diff-split-100x30", tabFrame(t, tabDiff, splitCols, 30, func(st *frameState) { st.split = true }))
	golden.Check(t, "compare-80x24", tabFrame(t, tabCompare, minCols, minRows, func(st *frameState) {
		st.target, st.baseline = target{root: "a1b2c3d4e5f6", bundle: "4232"}, "4301"
	}))
	golden.Check(t, "compare-nobaseline-80x24", tabFrame(t, tabCompare, minCols, minRows, nil))
	golden.Check(t, "cost-80x24", tabFrame(t, tabCost, minCols, minRows, nil))
	golden.Check(t, "precision-80x24", tabFrame(t, tabPrecision, minCols, minRows, nil))
	golden.Check(t, "help-80x24", tabFrame(t, tabQueue, minCols, minRows, func(st *frameState) { st.help = true }))
	golden.Check(t, "picker-80x24", tabFrame(t, tabCompare, minCols, minRows, func(st *frameState) {
		st.target = target{root: "a1b2c3d4e5f6", bundle: "4232"}
		st.picker = &picker{rows: []string{"local-feature-branch-with-a-very-long-name", "4301"}, pos: 1}
	}))
}

func TestDetailNamesTheSeverityTheGateStopsFrom(t *testing.T) {
	t.Parallel()
	got := tabFrame(t, tabDetail, minCols, minRows, func(st *frameState) { st.check = "important" })
	if !strings.Contains(got, "gate FAIL (stops from important on)") {
		t.Fatalf("frame lacks the severity:\n%s", got)
	}
}

func TestDetailShowsTheNoteOfTheGate(t *testing.T) {
	t.Parallel()
	const note = "not compared with what is checked out"
	st := tabState(t, tabDetail, nil)
	draw := func() string {
		return compose(st, minCols, minRows, look{pal: &paletteMono, cs: charsetUnicode}).lines()
	}
	if frame := draw(); strings.Contains(frame, "gate: ") {
		t.Errorf("a gate without a note:\n%s", frame)
	}
	view := detailFixture("", "local-work")
	gate, _ := view.Data.Get("gate")
	asObj(gate).Set("note", note)
	st.detail = decodeDetail(view)
	frame := draw()
	for _, want := range []string{"gate: " + note, "SEV STATUS", "Typo in the install line."} {
		if !strings.Contains(frame, want) {
			t.Errorf("the frame lacks %q:\n%s", want, frame)
		}
	}
}

func TestDetailRefusalShowsInTheTab(t *testing.T) {
	t.Parallel()
	got := tabFrame(t, tabDetail, minCols, minRows, func(st *frameState) {
		st.target = target{root: "a1b2c3d4e5f6", bundle: "77"}
	})
	if !strings.Contains(got, " 77: bundle-unreadable: findings.json is a FIFO") || !strings.Contains(got, "[3 Detail]") {
		t.Fatalf("frame lacks the refusal in the Detail body:\n%s", got)
	}
}

func FuzzDecode(f *testing.F) {
	for _, seed := range []string{
		`{}`, `{"rows":[{"open":1}],"counts":null}`, `{"report":{"items":[{"body":"\u001b[2J"}]}}`,
		`{"files":[{"hunks":[{"lines":[{"kind":"add","new_no":-3}]}]}]}`, `{"cost":{"rows":[{"est_usd":1e308}]}}`, `[1,2]`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(checkDecodeAny)
}

func checkDecodeAny(t *testing.T, raw []byte) {
	v, err := jq.DecodeOrdered(raw)
	if err != nil {
		return
	}
	data := asObj(v)
	view := &query.View{Data: data}
	st := &frameState{
		snap: decode(view, view), detail: decodeDetail(view), diff: decodeDiff(view),
		cmp: decodeCompare(view), cost: decodeCost(view), prec: decodePrecision(view),
	}
	for tb := range tabCount {
		st.tab = tb
		checkFrameInert(t, tb, compose(st, minCols, minRows, look{pal: &paletteMono, cs: charsetUnicode}).lines())
	}
}

func TestOnceFramesNameNoKeys(t *testing.T) {
	t.Parallel()
	for _, live := range []bool{false, true} {
		frames := hintFrames(t, live)
		for _, hint := range []string{"press b", "press Enter"} {
			if strings.Contains(frames, hint) != live {
				t.Fatalf("live=%v: %q present=%v, want %v:\n%s", live, hint, !live, live, frames)
			}
		}
	}
	if frames := hintFrames(t, false); !strings.Contains(frames, "no readable bundle to show") {
		t.Fatalf("--once Detail with no bundle lacks its plain message:\n%s", frames)
	}
}

func hintFrames(t *testing.T, live bool) string {
	t.Helper()
	cmp := tabState(t, tabCompare, nil)
	cmp.live = live
	empty := &frameState{tab: tabDetail, live: live, snap: &snapshot{}}
	lk := look{pal: &paletteMono, cs: charsetUnicode}
	return compose(cmp, minCols, minRows, lk).lines() + compose(empty, minCols, minRows, lk).lines()
}
