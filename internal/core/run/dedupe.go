package run

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	"github.com/stainless-code/verdict/internal/evidence"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	crossSameAs      = "same_as"
	crossOrigin      = "origin"
	unionFindings    = "findings"
	findingPath      = "path"
	findingLine      = "line"
	findingStartLine = "start_line"
	findingSide      = "side"
	crossVerdict     = "verdict"
	crossConfirmed   = "confirmed"
	shortSigLen      = 12
	planChecks       = "checks"
)

type unionIndex struct {
	rows       map[string]*jq.Obj
	origins    map[string][]string
	identities []any
	order      []string
}

func indexUnion(review, plan *jq.Obj) *unionIndex {
	u := &unionIndex{rows: map[string]*jq.Obj{}, origins: map[string][]string{}, identities: panelcore.Findings(review)}
	findings, _ := review.Get(unionFindings)
	for i, value := range jq.Elements(findings) {
		row, ok := value.(*jq.Obj)
		if !ok || i >= len(u.identities) {
			continue
		}
		signature := jq.StrOf(readcommon.FieldOf(u.identities[i], crossSig))
		u.rows[signature] = row
		u.order = append(u.order, signature)
	}
	checks, _ := plan.Get(planChecks)
	for _, check := range jq.Elements(checks) {
		signature := jq.StrOf(readcommon.FieldOf(check, crossSig))
		u.origins[signature] = append(u.origins[signature], jq.StrOf(readcommon.FieldOf(check, crossOrigin)))
	}
	return u
}

func ownFindings(plan, review *jq.Obj, checker string) []any {
	u := indexUnion(review, plan)
	out := []any{}
	for _, signature := range u.order {
		if !soleOrigin(u.origins[signature], checker) {
			continue
		}
		out = append(out, ownFinding(signature, u.rows[signature]))
	}
	return out
}

func ownFinding(signature string, row *jq.Obj) *jq.Obj {
	own := jq.NewObj(crossSig, signature, findingPath, readcommon.FieldOf(row, findingPath))
	for _, key := range []string{findingStartLine, findingLine, findingSide} {
		if value, ok := row.Get(key); ok && value != nil {
			own.Set(key, value)
		}
	}
	own.Set("claim", readcommon.FieldOf(row, "claim"))
	return own
}

func soleOrigin(origins []string, finder string) bool {
	return len(origins) == 1 && origins[0] == finder
}

type sameAsPair struct {
	checked, own, checker string
}

type crossVerdicts map[[2]string]string

func indexVerdicts(results []any) crossVerdicts {
	out := crossVerdicts{}
	for _, row := range results {
		key := [2]string{jq.StrOf(readcommon.FieldOf(row, crossSig)), jq.StrOf(readcommon.FieldOf(row, crossChecker))}
		out[key] = jq.StrOf(readcommon.FieldOf(row, crossVerdict))
	}
	return out
}

func (u *unionIndex) sameAsPairs(results []any) ([]sameAsPair, []string) {
	var pairs []sameAsPair
	var notes []string
	verdicts := indexVerdicts(results)
	partner := map[string]string{}
	for _, row := range u.canonical(results) {
		pair, note, accepted := u.pairRow(row, verdicts, partner)
		if note != "" {
			notes = append(notes, note)
		}
		if accepted {
			partner[pair.checked], partner[pair.own] = pair.own, pair.checked
			pairs = append(pairs, pair)
		}
	}
	return pairs, notes
}

func (u *unionIndex) pairRow(row any, verdicts crossVerdicts, partner map[string]string) (sameAsPair, string, bool) {
	named := jq.StrOf(readcommon.FieldOf(row, crossSameAs))
	if named == "" {
		return sameAsPair{}, "", false
	}
	pair := sameAsPair{
		checked: jq.StrOf(readcommon.FieldOf(row, crossSig)), checker: jq.StrOf(readcommon.FieldOf(row, crossChecker)),
		own: readcommon.ResolveSig(u.identities, named),
	}
	if partner[pair.checked] == pair.own && partner[pair.own] == pair.checked {
		return pair, "", false
	}
	if problem := u.sameAsProblem(row, pair, verdicts, partner); problem != "" {
		return pair, core.Msgf("%s's cross check named finding %s same_as %s; ignored: %s",
			pair.checker, shortSig(pair.checked), shortSig(named), problem), false
	}
	return pair, "", true
}

func (u *unionIndex) canonical(results []any) []any {
	rank := make(map[string]int, len(u.order))
	for i, signature := range u.order {
		rank[signature] = i
	}
	out := slices.Clone(results)
	slices.SortStableFunc(out, func(a, b any) int {
		if diff := rank[jq.StrOf(readcommon.FieldOf(a, crossSig))] - rank[jq.StrOf(readcommon.FieldOf(b, crossSig))]; diff != 0 {
			return diff
		}
		return strings.Compare(jq.StrOf(readcommon.FieldOf(a, crossChecker)), jq.StrOf(readcommon.FieldOf(b, crossChecker)))
	})
	return out
}

func finderID(index int) string { return fmt.Sprintf("finder-%d", index+1) }

func otherFinder(finder string) string {
	if finder == finderID(0) {
		return finderID(1)
	}
	return finderID(0)
}

func (u *unionIndex) sameAsProblem(row any, pair sameAsPair, verdicts crossVerdicts, partner map[string]string) string {
	opposite := otherFinder(pair.checker)
	switch {
	case readcommon.FieldOf(row, crossVerdict) != crossConfirmed:
		return "only a confirmed check can name a duplicate"
	case pair.own == "NONE" || pair.own == "MANY":
		return "it names no single finding in the union"
	case !soleOrigin(u.origins[pair.own], pair.checker):
		return "it names a finding the checker did not report alone"
	case u.rows[pair.checked] == nil || !soleOrigin(u.origins[pair.checked], opposite):
		return "the checked finding is not the other finder's alone"
	case partner[pair.checked] != "" || partner[pair.own] != "":
		return "a finding merges at most once"
	}
	switch verdict, checked := verdicts[[2]string{pair.own, opposite}]; {
	case !checked:
		return "the named finding has no check from the other checker"
	case verdict != crossConfirmed:
		return "the named finding was not confirmed by the other checker"
	}
	return anchorProblem(u.rows[pair.checked], u.rows[pair.own])
}

func anchorProblem(checked, own *jq.Obj) string {
	checkedPath, ownPath := jq.StrOf(readcommon.FieldOf(checked, findingPath)), jq.StrOf(readcommon.FieldOf(own, findingPath))
	if checkedPath != ownPath {
		return fmt.Sprintf("it names a finding in %s, not %s", ownPath, checkedPath)
	}
	if quoteSide(checked) != quoteSide(own) {
		return "it names a finding on the other side of the diff"
	}
	checkedStart, checkedEnd, checkedOK := lineSpan(checked)
	ownStart, ownEnd, ownOK := lineSpan(own)
	if !checkedOK || !ownOK {
		return "a finding without a line cannot merge"
	}
	if checkedStart-1 > ownEnd || ownStart-1 > checkedEnd {
		return fmt.Sprintf("it names a finding at %s, not overlapping or adjacent to %s",
			spanText(ownStart, ownEnd), spanText(checkedStart, checkedEnd))
	}
	return ""
}

func lineSpan(row *jq.Obj) (int, int, bool) {
	end, ok := jq.IntOf(readcommon.FieldOf(row, findingLine))
	if !ok || end < 1 {
		return 0, 0, false
	}
	start, ok := jq.IntOf(readcommon.FieldOf(row, findingStartLine))
	if !ok || start < 1 || start > end {
		start = end
	}
	return start, end, true
}

func spanText(start, end int) string {
	if start == end {
		return fmt.Sprintf("line %d", start)
	}
	return fmt.Sprintf("lines %d-%d", start, end)
}

func shortSig(signature string) string {
	if runes := []rune(signature); len(runes) > shortSigLen {
		return string(runes[:shortSigLen])
	}
	return signature
}

func (c *coordinator) dedupe() *core.RefusalError {
	results := jq.Elements(readcommon.FieldOf(c.binding, crossResults))
	u := indexUnion(c.review, c.plan)
	pairs, notes := u.sameAsPairs(results)
	for _, row := range results {
		if obj, ok := row.(*jq.Obj); ok {
			obj.Delete(crossSameAs)
		}
	}
	for _, note := range notes {
		c.st.warn(note)
	}
	if len(pairs) == 0 {
		return nil
	}
	diff, ref := snapshotBytes(c.dir, "full.diff")
	if ref != nil {
		return ref
	}
	idx := evidence.IndexDiff(diff)
	merged := u.mergePairs(pairs, func(row *jq.Obj) bool { return findingQuoteVerified(idx, row) })
	for _, m := range merged {
		c.st.human(core.Msgf("» merged duplicate finding %s into %s (%s named it same_as)",
			shortSig(m.dropped), shortSig(m.kept), m.checker))
	}
	c.review = mergedReview(c.review, u, merged)
	c.plan = mergedPlan(c.plan, u, merged)
	rekeyResults(results, survivors(merged))
	c.rename(results, u.renamed(c.review, merged))
	c.plan.Set("review_sha256", shaHex(coordinatorBytes(c.review)))
	return c.republishUnion()
}

func (c *coordinator) republishUnion() *core.RefusalError {
	if ref := writeCoordinator(c.dir, reviewFile, c.review); ref != nil {
		return ref
	}
	planPath := filepath.Join(verificationDir, "plan.json")
	if ref := writeCoordinator(c.dir, planPath, c.plan); ref != nil {
		return ref
	}
	c.binding.Set("review_sha256", shaHex(coordinatorBytes(c.review)))
	c.binding.Set("plan_sha256", shaHex(coordinatorBytes(c.plan)))
	return c.bind(reviewFile, planPath)
}

func findingQuoteVerified(idx *evidence.DiffIndex, row *jq.Obj) bool {
	line, _ := jq.IntOf(readcommon.FieldOf(row, findingLine))
	start, _ := jq.IntOf(readcommon.FieldOf(row, findingStartLine))
	return evidence.MatchQuote(idx, evidence.QuoteRequest{
		Path: jq.StrOf(readcommon.FieldOf(row, findingPath)), Side: quoteSide(row),
		Line: line, StartLine: start, Quote: jq.StrOf(readcommon.FieldOf(row, "quote")),
	}).Verified()
}

type mergedFinding struct {
	row                    *jq.Obj
	kept, dropped, checker string
}

func (u *unionIndex) mergePairs(pairs []sameAsPair, verified func(*jq.Obj) bool) []mergedFinding {
	out := make([]mergedFinding, 0, len(pairs))
	for _, pair := range pairs {
		kept, dropped := pair.checked, pair.own
		if verified(u.rows[pair.own]) && !verified(u.rows[pair.checked]) {
			kept, dropped = pair.own, pair.checked
		}
		row := cloneUnionRow(u.rows[kept])
		foldStronger(row, u.rows[dropped])
		out = append(out, mergedFinding{row: row, kept: kept, dropped: dropped, checker: pair.checker})
	}
	return out
}

var rigorRungs = []string{"said", "pointed", "walked", "ran", "reproduced"}

func foldStronger(row, dropped *jq.Obj) {
	severity := readcommon.FieldOf(dropped, unionSeverity)
	if core.TierRank(severity) < core.TierRank(readcommon.FieldOf(row, unionSeverity)) {
		row.Set(unionSeverity, severity)
	}
	if category := readcommon.FieldOf(dropped, "category"); category != nil && readcommon.FieldOf(row, "category") == nil {
		row.Set("category", category)
	}
	rigor := jq.StrOf(readcommon.FieldOf(dropped, "rigor"))
	if slices.Index(rigorRungs, rigor) <= slices.Index(rigorRungs, jq.StrOf(readcommon.FieldOf(row, "rigor"))) {
		return
	}
	row.Set("rigor", rigor)
	if reproduction, ok := dropped.Get("reproduction"); ok {
		row.Set("reproduction", reproduction)
	} else {
		row.Delete("reproduction")
	}
}

func survivors(merged []mergedFinding) map[string]string {
	out := make(map[string]string, len(merged))
	for _, m := range merged {
		out[m.dropped] = m.kept
	}
	return out
}

func mergedOrder(u *unionIndex, merged []mergedFinding) ([]string, map[string]*jq.Obj) {
	rows := make(map[string]*jq.Obj, len(u.rows))
	maps.Copy(rows, u.rows)
	for _, m := range merged {
		rows[m.kept] = m.row
		delete(rows, m.dropped)
	}
	order := make([]string, 0, len(rows))
	for _, signature := range u.order {
		if rows[signature] != nil {
			order = append(order, signature)
		}
	}
	slices.SortStableFunc(order, func(a, b string) int {
		rank := core.TierRank(readcommon.FieldOf(rows[a], unionSeverity)) - core.TierRank(readcommon.FieldOf(rows[b], unionSeverity))
		if rank != 0 {
			return rank
		}
		return strings.Compare(a, b)
	})
	return order, rows
}

func mergedReview(review *jq.Obj, u *unionIndex, merged []mergedFinding) *jq.Obj {
	order, rows := mergedOrder(u, merged)
	findings := make([]any, 0, len(order))
	for _, signature := range order {
		findings = append(findings, rows[signature])
	}
	out := cloneUnionRow(review)
	out.Set(unionFindings, findings)
	out.Set("summary", fmt.Sprintf("Two-finder union: %d findings.", len(findings)))
	if specs, ok := review.Get(unionSpecChecks); ok && specs != nil {
		out.Set(unionSpecChecks, rekeySpecChecks(jq.Elements(specs), u, survivors(merged)))
	}
	return out
}

func rekeySpecChecks(specs []any, u *unionIndex, folded map[string]string) []any {
	out := make([]any, 0, len(specs))
	for _, spec := range specs {
		row, ok := spec.(*jq.Obj)
		if !ok {
			out = append(out, spec)
			continue
		}
		citation := jq.StrOf(readcommon.FieldOf(row, "finding_sig"))
		if citation == "" {
			out = append(out, row)
			continue
		}
		if kept := folded[readcommon.ResolveSig(u.identities, citation)]; kept != "" {
			row = cloneUnionRow(row)
			row.Set("finding_sig", kept)
		}
		out = append(out, row)
	}
	return out
}

func mergedPlan(plan *jq.Obj, u *unionIndex, merged []mergedFinding) *jq.Obj {
	order, _ := mergedOrder(u, merged)
	folded := survivors(merged)
	checks, _ := plan.Get(planChecks)
	sources, _ := plan.Get("sources")
	bySig := groupChecks(jq.Elements(checks), folded)
	origins := groupOrigins(jq.Elements(sources), folded)
	notes := map[string]*jq.Obj{}
	for _, m := range merged {
		notes[m.kept] = jq.NewObj(crossSig, m.dropped, crossChecker, m.checker)
	}
	newChecks, newSources := []any{}, []any{}
	for _, signature := range order {
		slices.SortStableFunc(bySig[signature], byFinder(crossOrigin))
		newChecks = append(newChecks, bySig[signature]...)
		slices.SortStableFunc(origins[signature], byFinder(unionFinder))
		source := jq.NewObj(crossSig, signature, "origins", origins[signature])
		if note := notes[signature]; note != nil {
			source.Set("merged", note)
		}
		newSources = append(newSources, source)
	}
	out := cloneUnionRow(plan)
	out.Set(planChecks, newChecks)
	out.Set("sources", newSources)
	return out
}

func groupChecks(checks []any, folded map[string]string) map[string][]any {
	out := map[string][]any{}
	for _, check := range checks {
		obj, ok := check.(*jq.Obj)
		if !ok {
			continue
		}
		row := cloneUnionRow(obj)
		signature := jq.StrOf(readcommon.FieldOf(row, crossSig))
		if kept := folded[signature]; kept != "" {
			signature = kept
			row.Set(crossSig, kept)
		}
		out[signature] = append(out[signature], row)
	}
	return out
}

func groupOrigins(sources []any, folded map[string]string) map[string][]any {
	out := map[string][]any{}
	for _, source := range sources {
		signature := jq.StrOf(readcommon.FieldOf(source, crossSig))
		if kept := folded[signature]; kept != "" {
			signature = kept
		}
		out[signature] = append(out[signature], jq.Elements(readcommon.FieldOf(source, "origins"))...)
	}
	return out
}

func byFinder(key string) func(a, b any) int {
	return func(a, b any) int {
		return strings.Compare(jq.StrOf(readcommon.FieldOf(a, key)), jq.StrOf(readcommon.FieldOf(b, key)))
	}
}

func rekeyResults(results []any, names map[string]string) { rekey(results, crossSig, names) }

func rekey(rows []any, key string, names map[string]string) {
	for _, row := range rows {
		obj, ok := row.(*jq.Obj)
		if !ok {
			continue
		}
		if name := names[jq.StrOf(readcommon.FieldOf(obj, key))]; name != "" {
			obj.Set(key, name)
		}
	}
}

// renamed lists the findings that a merge gave another name. A finding is named
// by its words alone while no other one says the same, so the name of the last
// one left changes with the merge.
func (u *unionIndex) renamed(review *jq.Obj, merged []mergedFinding) map[string]string {
	order, _ := mergedOrder(u, merged)
	names := map[string]string{}
	for i, finding := range panelcore.Findings(review) {
		if name := jq.StrOf(readcommon.FieldOf(finding, crossSig)); i < len(order) && name != order[i] {
			names[order[i]] = name
		}
	}
	return names
}

func (c *coordinator) rename(results []any, names map[string]string) {
	rekey(results, crossSig, names)
	for _, key := range []string{planChecks, "sources"} {
		rows, _ := c.plan.Get(key)
		rekey(jq.Elements(rows), crossSig, names)
	}
	specs, _ := c.review.Get(unionSpecChecks)
	rekey(jq.Elements(specs), "finding_sig", names)
}
