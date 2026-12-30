package reportcore

import (
	"fmt"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/evidence"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const (
	specViolated = evidence.SpecStatusViolated
	specUnmet    = evidence.SpecStatusUnmet
)

type pointStanding int

const (
	pointMet pointStanding = iota
	pointNotMet
	pointSplit
	pointUnconfirmed
	pointUnread
	pointNotApplicable
	pointUngraded
)

// specPoint is one point of the issue with what every reviewer said about it.
type specPoint struct {
	item     string
	statuses []string
	standing pointStanding
}

func specPointsOf(st *state, checks []core.SpecCheck) []specPoint {
	points := groupSpecChecks(checks)
	for i := range points {
		points[i].standing = pointStandingOf(st, &points[i])
	}
	return points
}

// groupSpecChecks puts the rows of one point together, whatever marker each
// reviewer copied and in whatever order the rows stand.
func groupSpecChecks(checks []core.SpecCheck) []specPoint {
	numbers := numbersOfItems(checks)
	var points []specPoint
	at := make(map[string]int)
	for i := range checks {
		key, number := evidence.SpecItemKey(checks[i].Item)
		if len(numbers[key]) > 1 {
			key += newline + number
		}
		n, known := at[key]
		if !known {
			n = len(points)
			at[key] = n
			points = append(points, specPoint{item: checks[i].Item})
		}
		points[n].statuses = append(points[n].statuses, checks[i].Status)
	}
	return points
}

// ungradedPoints are the points of the issue this review says nothing about.
func ungradedPoints(st *state, checks []core.SpecCheck) []specPoint {
	var blocks []evidence.SpecBlock
	for _, block := range readcommon.ContextBlocks(st.dir, "spec") {
		blocks = append(blocks, evidence.SpecBlock{Index: block.Index, Text: block.Body})
	}
	citations := make([]string, len(checks))
	for i := range checks {
		citations[i] = checks[i].Item
	}
	var points []specPoint
	for _, item := range evidence.UngradedItems(evidence.EnumerateSpecItems(blocks), citations) {
		text, _ := evidence.SpecItemKey(item.Text)
		points = append(points, specPoint{item: text, standing: pointUngraded})
	}
	return points
}

// numbersOfItems are the numbers each text is listed under.
func numbersOfItems(checks []core.SpecCheck) map[string]map[string]bool {
	numbers := make(map[string]map[string]bool)
	for i := range checks {
		key, number := evidence.SpecItemKey(checks[i].Item)
		if number == "" {
			continue
		}
		if numbers[key] == nil {
			numbers[key] = make(map[string]bool)
		}
		numbers[key][number] = true
	}
	return numbers
}

func pointStandingOf(st *state, point *specPoint) pointStanding {
	twoReviewers := st.execution.CrossRequired
	bad, met, none := point.count(specViolated, specUnmet), point.count(evidence.SpecStatusMet), point.count(evidence.SpecStatusNA)
	switch {
	case twoReviewers && st.execution.Gap != "":
		return pointUnconfirmed
	case twoReviewers && bad > 0 && bad < len(point.statuses):
		return pointSplit
	case bad > 0:
		return pointNotMet
	case bad+met+none < len(point.statuses):
		return pointUnread
	case met == 0:
		return pointNotApplicable
	}
	return pointMet
}

func (p *specPoint) count(want ...string) int {
	n := 0
	for _, status := range p.statuses {
		if slices.Contains(want, status) {
			n++
		}
	}
	return n
}

func (p *specPoint) violated() bool {
	return slices.Contains(p.statuses, specViolated)
}

func gateSpecCheck(st *state) core.GateDimension {
	if st.specUnread != "" {
		return core.GateDimension{ID: dimSpec, Status: dimUnknown, Detail: st.specUnread}
	}
	var failed, open []*specPoint
	for i := range st.specPoints {
		switch point := &st.specPoints[i]; point.standing {
		case pointNotMet:
			failed = append(failed, point)
		case pointSplit, pointUnconfirmed, pointUnread:
			open = append(open, point)
		// Enough points are graded, or the evidence dimension says no.
		case pointMet, pointNotApplicable, pointUngraded:
		}
	}
	slices.SortStableFunc(open, func(a, b *specPoint) int { return openRank(a) - openRank(b) })
	count := len(failed) + len(open)
	switch {
	case count == 0:
		return core.GateDimension{ID: dimSpec, Status: dimPass, Count: new(0), Detail: "no violated spec check"}
	case len(failed) == 0:
		return core.GateDimension{ID: dimSpec, Status: dimUnknown, Count: new(count), Detail: openPointDetail(open)}
	}
	return core.GateDimension{ID: dimSpec, Status: dimFail, Count: new(count), Detail: failedPointDetail(failed, count)}
}

// openRank puts a point a reviewer calls not met before the others.
func openRank(p *specPoint) int {
	if p.bad() {
		return 0
	}
	return 1
}

func failedPointDetail(failed []*specPoint, count int) string {
	first := failed[0]
	detail := "unmet spec check: " + first.item
	if first.violated() {
		detail = "violated spec check: " + first.item
	}
	if count == 1 {
		return detail
	}
	violated := 0
	for _, point := range failed {
		if point.violated() {
			violated++
		}
	}
	if violated == count {
		return fmt.Sprintf("%d violated spec checks: %s", count, first.item)
	}
	return fmt.Sprintf("%d failed spec checks: %s", count, detail)
}

func openPointDetail(open []*specPoint) string {
	first := open[0]
	one, many := "the two reviewers do not agree whether this point is met: ",
		"the two reviewers do not agree whether %d points are met, the first is: "
	switch {
	case first.standing == pointUnread:
		one, many = "the stored review holds a result this version does not know for this point: ",
			"the stored review holds results this version does not know for %d points, the first is: "
	case first.standing == pointUnconfirmed && first.bad():
		one, many = "a reviewer says this point is not met, but the review did not finish, so nobody confirmed it: ",
			"the review did not finish, so nobody confirmed %d points, a reviewer says this one is not met: "
	case first.standing == pointUnconfirmed:
		one, many = "the review did not finish, so nobody confirmed this point: ",
			"the review did not finish, so nobody confirmed %d points, the first is: "
	}
	if len(open) == 1 {
		return one + first.item
	}
	return fmt.Sprintf(many, len(open)) + first.item
}

func (p *specPoint) bad() bool { return p.violated() || slices.Contains(p.statuses, specUnmet) }

// gateTries are the ways out that depend on more than a dimension's status.
func gateTries(st *state) map[string]string {
	if broken := st.reviews.Broken; broken != "" {
		again := "record the review again"
		if broken == readcommon.PostSuffix[1:] {
			again = "post the review again"
		}
		again += ", " + broken + " cannot be read"
		return map[string]string{dimCoverage: again, dimSpec: again, dimEvidence: again}
	}
	if try := specTry(st); try != "" {
		return map[string]string{dimSpec: try}
	}
	return nil
}

// specTry is the way out of points nobody knows the standing of: "" when every
// point has one.
func specTry(st *state) string {
	switch {
	case st.specUnread == specUngradedReason:
		return "run the review again, so that a reviewer grades every point"
	case st.specUnread != "", slices.ContainsFunc(st.specPoints, func(p specPoint) bool { return p.standing == pointUnread }):
		return "record or post the review again with this version of verdict"
	}
	return ""
}

var pointWords = map[pointStanding]struct{ row, total string }{
	pointMet:           {"met", "met"},
	pointNotMet:        {"not met", "not met"},
	pointSplit:         {"not agreed", "the reviewers do not agree on"},
	pointUnconfirmed:   {"not confirmed", "not confirmed"},
	pointUnread:        {"not readable", "not readable"},
	pointNotApplicable: {"does not apply", "does not apply"},
	pointUngraded:      {"not graded", "not graded"},
}

func specPointsHuman(points []specPoint) []string {
	if len(points) == 0 {
		return nil
	}
	counts := make(map[pointStanding]int)
	rows := make([]string, 0, len(points)+1)
	rows = append(rows, "")
	for i := range points {
		counts[points[i].standing]++
		item := strings.Join(strings.Fields(points[i].item), " ")
		rows = append(rows, fmt.Sprintf("  %-14s  %s", pointWords[points[i].standing].row, untrusted.Line(item)))
	}
	var totals []string
	for standing := pointMet; standing <= pointUngraded; standing++ {
		if counts[standing] > 0 {
			totals = append(totals, fmt.Sprintf("%d %s", counts[standing], pointWords[standing].total))
		}
	}
	rows[0] = "points of the issue: " + strings.Join(totals, ", ")
	return rows
}
