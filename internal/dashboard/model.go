package dashboard

import (
	"strings"

	"github.com/stainless-code/verdict/internal/core/query"
)

type tab uint8

const (
	tabOverview tab = iota
	tabQueue
	tabDetail
	tabDiff
	tabCompare
	tabCost
	tabPrecision
	tabCount
)

var tabLabels = [tabCount]string{
	"1 Overview", "2 Queue", "3 Detail", "4 Diff", "5 Compare", "6 Cost", "7 Precision",
}

var tabNames = [tabCount]string{"overview", "queue", "detail", "diff", "compare", "cost", "precision"}

const splitCols = 100

type frameState struct {
	snap      *snapshot
	detail    *detailData
	diff      *diffData
	cmp       *compareData
	cost      *tableData
	prec      *tableData
	picker    *picker
	target    target
	repo      string
	baseline  string
	check     string
	tabErr    string
	note      string
	search    string
	pos       [tabCount]int
	page      int
	width     int
	costBy    int
	precBy    int
	tab       tab
	live      bool
	split     bool
	help      bool
	searching bool
	composing bool
}

type picker struct {
	rows []string
	pos  int
}

type row struct {
	draw   func(g *grid, y int, cs charset)
	target *target
	key    string
	sig    string
}

type want struct {
	target   target
	baseline string
	by       string
	repo     string
	tab      tab
}

func (st *frameState) want() want {
	w := want{tab: st.tab, target: st.target, baseline: st.baseline}
	switch st.tab {
	case tabCost:
		w.by = query.CostDimensions()[st.costBy]
	case tabPrecision:
		w.by = query.PrecisionDimensions()[st.precBy]
	default:
	}
	return w
}

type action uint8

const (
	actNone action = iota
	actQuit
	actReload
	actRefresh
	actCopy
)

func (st *frameState) visibleRows() []row {
	all := tabRows(st)
	if st.search == "" {
		return all
	}
	q := strings.ToLower(st.search)
	var out []row
	for _, r := range all {
		if r.key != "" && strings.Contains(strings.ToLower(r.key), q) {
			out = append(out, r)
		}
	}
	return out
}

func (st *frameState) selected() (row, bool) {
	rows := st.visibleRows()
	if len(rows) == 0 {
		return row{}, false
	}
	return rows[min(st.pos[st.tab], len(rows)-1)], true
}

func (st *frameState) move(delta int) {
	n := len(st.visibleRows())
	st.pos[st.tab] = max(0, min(st.pos[st.tab]+delta, n-1))
}

func (st *frameState) halfPage() int { return max(st.page/2, 1) }

func (st *frameState) lastWidth() int { return st.width }
