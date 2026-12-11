package risk

import (
	"encoding/json"
	"strconv"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// The published score weights. They are code constants so a stored score
// never changes meaning.
const (
	WeightReach    = 35
	WeightChurn    = 25
	WeightCategory = 25
	WeightRung     = 15
	scoreScale     = WeightReach + WeightChurn + WeightCategory + WeightRung
)

const (
	impactSuffix   = "/impact.json"
	findingsSuffix = "/findings.json"
	bandTop        = 1 << 30
)

type band struct {
	upTo   int
	points int
}

var (
	reachBands = []band{{0, 0}, {3, 25}, {10, 50}, {25, 75}, {bandTop, 100}}
	churnBands = []band{{20, 0}, {100, 25}, {300, 50}, {800, 75}, {bandTop, 100}}
)

var (
	categoryPoints = map[string]int{
		"security":            100,
		"logic":               75,
		"performance":         50,
		"edge-case":           50,
		"accidental-commit":   50,
		"other":               25,
		core.CategoryUntagged: 25,
		"style":               0,
		"docs":                0,
	}
	rungPoints = map[string]int{
		core.RungSaid:       100,
		core.RungPointed:    75,
		core.RungWalked:     25,
		core.RungRan:        0,
		core.RungReproduced: 0,
	}
)

// Score computes the advisory 0..100 triage score for one bundle from its own
// artifacts. A component whose artifact was not read stays unmeasured at 0
// points.
func Score(dir string, entries []any) *core.RiskScore {
	findingsRead := isRegular(dir + findingsSuffix)
	out := &core.RiskScore{
		Reach:    reachScore(dir),
		Churn:    churnScore(dir),
		Category: categoryScore(entries, findingsRead),
		Rung:     rungScore(entries, findingsRead),
	}
	for _, measured := range []bool{out.Reach.Measured, out.Churn.Measured, out.Category.Measured, out.Rung.Measured} {
		if measured {
			out.Measured++
		}
	}
	out.Value = (WeightReach*out.Reach.Points + WeightChurn*out.Churn.Points +
		WeightCategory*out.Category.Points + WeightRung*out.Rung.Points) / scoreScale
	return out
}

func reachScore(dir string) core.RiskReach {
	out := core.RiskReach{Weight: WeightReach}
	raw, err := jq.CappedFile(dir+impactSuffix, jq.MaxFindingsBytes)
	if err != nil {
		return out
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return out
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return out
	}
	out.Symbols = impactCount(m, "symbols")
	out.Callers = impactCount(m, "callers")
	if stale, ok := m["stale"].(bool); ok {
		out.Stale = &stale
	}
	if out.Symbols == nil || out.Callers == nil {
		return out
	}
	out.Measured = true
	out.Points = bandPoints(*out.Symbols+*out.Callers, reachBands)
	return out
}

func impactCount(m map[string]any, key string) *int {
	list, ok := jq.AsMap(m[key])
	if !ok {
		return nil
	}
	lit, ok := list["count"].(json.Number)
	if !ok {
		return nil
	}
	n, err := strconv.Atoi(lit.String())
	if err != nil || n < 0 || n > bandTop {
		return nil
	}
	return &n
}

func churnScore(dir string) core.RiskChurn {
	out := core.RiskChurn{Weight: WeightChurn}
	raw, err := jq.CappedFile(dir+fullDiffSuffix, jq.MaxFindingsBytes)
	if err != nil {
		return out
	}
	out.Measured = true
	files := hunks.Files(string(raw))
	for i := range files {
		out.Files++
		out.Additions += files[i].Additions
		out.Deletions += files[i].Deletions
		out.Hunks += files[i].HunkCount
	}
	out.Points = bandPoints(out.Additions+out.Deletions, churnBands)
	return out
}

func categoryScore(entries []any, measured bool) core.RiskCategory {
	out := core.RiskCategory{Measured: measured, Weight: WeightCategory}
	for _, e := range openEntries(entries) {
		out.Open++
		category := core.CategoryOf(e)
		points := categoryPoints[category]
		if out.Worst == nil || points > out.Points {
			worst := category
			out.Worst = &worst
			out.Points = points
		}
	}
	return out
}

func rungScore(entries []any, measured bool) core.RiskRung {
	open := openEntries(entries)
	out := core.RiskRung{Measured: measured, Weight: WeightRung, Open: len(open)}
	weakest, named := weakestRung(open)
	if weakest != "" {
		out.Points = rungPoints[weakest]
		if named {
			out.Weakest = &weakest
		}
	}
	return out
}

func weakestRung(open []any) (string, bool) {
	weakest, weakestRank := "", -1
	named := true
	for _, e := range open {
		rung := core.RungOf(e)
		if rung == "" {
			rung, named = core.RungSaid, false
		}
		if rank := rungOrder(rung); rank > weakestRank {
			weakest, weakestRank = rung, rank
		}
	}
	return weakest, named
}

func rungOrder(rung string) int {
	for i, name := range core.RungValues {
		if name == rung {
			return i
		}
	}
	return len(core.RungValues)
}

func openEntries(entries []any) []any {
	out := make([]any, 0, len(entries))
	for _, e := range entries {
		if readcommon.StatusOf(e) == readcommon.StatusOpen {
			out = append(out, e)
		}
	}
	return out
}

func bandPoints(value int, bands []band) int {
	for _, b := range bands {
		if value <= b.upTo {
			return b.points
		}
	}
	return bands[len(bands)-1].points
}
