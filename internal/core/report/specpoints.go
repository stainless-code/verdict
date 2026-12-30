package reportcore

import (
	"fmt"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/reviewdoc"
	"github.com/stainless-code/verdict/internal/evidence"
	"github.com/stainless-code/verdict/internal/untrusted"
)

type pointStanding int

const (
	pointMet pointStanding = iota
	pointNotMet
	pointSplit
	pointUnconfirmed
	pointNotApplicable
)

// specPoint is one point of the issue with what every reviewer said about it.
type specPoint struct {
	item     string
	statuses []string
	standing pointStanding
}

func specPointsOf(st *state) []specPoint {
	points := groupSpecChecks(reviewdoc.SpecChecksOfBundle(st.dir))
	for i := range points {
		points[i].standing = pointStandingOf(st, &points[i])
	}
	return points
}

func groupSpecChecks(checks []core.SpecCheck) []specPoint {
	var points []specPoint
	byKey := make(map[string][]int)
	for i := range checks {
		check := &checks[i]
		key := evidence.SpecItemKey(check.Item)
		known := slices.IndexFunc(byKey[key], func(n int) bool {
			return evidence.SameSpecItem(points[n].item, check.Item)
		})
		if known >= 0 {
			point := &points[byKey[key][known]]
			point.statuses = append(point.statuses, check.Status)
			continue
		}
		byKey[key] = append(byKey[key], len(points))
		points = append(points, specPoint{item: check.Item, statuses: []string{check.Status}})
	}
	return points
}

func pointStandingOf(st *state, point *specPoint) pointStanding {
	bad, met := 0, 0
	for _, status := range point.statuses {
		switch status {
		case evidence.SpecStatusViolated, evidence.SpecStatusUnmet:
			bad++
		case evidence.SpecStatusMet:
			met++
		}
	}
	switch {
	case bad == 0 && met == 0:
		return pointNotApplicable
	case bad == 0:
		return pointMet
	case !st.execution.CrossRequired:
		return pointNotMet
	case st.execution.Gap != "":
		return pointUnconfirmed
	case bad < len(point.statuses):
		return pointSplit
	}
	return pointNotMet
}

func (p *specPoint) violated() bool {
	return slices.Contains(p.statuses, evidence.SpecStatusViolated)
}

func gateSpecCheck(st *state) core.GateDimension {
	var failed, open []*specPoint
	for i := range st.specPoints {
		switch point := &st.specPoints[i]; point.standing {
		case pointNotMet:
			failed = append(failed, point)
		case pointSplit, pointUnconfirmed:
			open = append(open, point)
		case pointMet, pointNotApplicable:
		}
	}
	count := len(failed) + len(open)
	switch {
	case count == 0:
		return core.GateDimension{ID: dimSpec, Status: dimPass, Count: new(0), Detail: "no violated spec check"}
	case len(failed) == 0:
		return core.GateDimension{ID: dimSpec, Status: dimUnknown, Count: new(count), Detail: openPointDetail(open)}
	}
	return core.GateDimension{ID: dimSpec, Status: dimFail, Count: new(count), Detail: failedPointDetail(failed, count)}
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
	if first.standing == pointUnconfirmed {
		if len(open) == 1 {
			return "a reviewer says this point is not met, but the review did not finish, so nobody confirmed it: " + first.item
		}
		return fmt.Sprintf("a reviewer says %d points are not met, but the review did not finish, so nobody confirmed them, "+
			"the first is: %s", len(open), first.item)
	}
	if len(open) == 1 {
		return "the two reviewers do not agree whether this point is met: " + first.item
	}
	return fmt.Sprintf("the two reviewers do not agree whether %d points are met, the first is: %s", len(open), first.item)
}

var pointWords = map[pointStanding]struct{ row, total string }{
	pointMet:           {"met", "met"},
	pointNotMet:        {"not met", "not met"},
	pointSplit:         {"not agreed", "the reviewers do not agree on"},
	pointUnconfirmed:   {"not confirmed", "not met but not confirmed"},
	pointNotApplicable: {"does not apply", "does not apply"},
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
	for _, standing := range []pointStanding{pointMet, pointNotMet, pointSplit, pointUnconfirmed, pointNotApplicable} {
		if counts[standing] > 0 {
			totals = append(totals, fmt.Sprintf("%d %s", counts[standing], pointWords[standing].total))
		}
	}
	rows[0] = "points of the issue: " + strings.Join(totals, ", ")
	return rows
}
