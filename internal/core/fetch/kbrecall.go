package fetchcore

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/pack"
	"github.com/stainless-code/verdict/internal/exclude"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/kb"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/provenance"
	"github.com/stainless-code/verdict/internal/storepath"
)

const statusIncluded = "included"

// writeKBRecall writes the scoped rules recalled onto a bundle as advisory
// context (kb.txt plus the kb-recall.json machine manifest): the store's
// top-3 ranked rules followed by every matching pack rule. No match, no
// store, or unreadable store: both files removed, no failure.
func writeKBRecall(ctx2 *fetchRunCtx, dir, extra string) {
	r := ctx2.runner
	mf, mfj := dir+suffixKBTxt, dir+suffixKBRecall
	files := recallFiles(dir, withoutExcluded(ctx2, extra))
	ranked, omitted, _ := recallRankedFor(r, files)
	packs := packRecallCands(ctx2.packs, files)
	outcome := buildKBOutcome(ranked, omitted, packs)
	if len(ranked) == 0 && len(packs) == 0 {
		clearKBRecall(mf, mfj)
		ctx2.kbOutcome = outcome
		return
	}
	ids, blocks := renderKBNote(ranked, packs)
	note := applyKBCap(ctx2, joinKBNote(blocks), blocks, outcome)
	// The atomic write is the one path: a reader never sees a torn note.
	if err := atomic.WriteFile(mf, []byte(note)); err != nil {
		r.Warn(fmt.Sprintf("could not write %s: %v", mf, err))
		ctx2.kbOutcome = outcome
		return
	}
	ctx2.kbOutcome = outcome
	if !writeKBManifest(r, mfj, mf, ranked, packs) {
		return
	}
	fmt.Fprint(r.Human, core.Msgf("» kb: %d rule(s) -> %s (%s)\n", len(ranked)+len(packs), mf, strings.Join(ids, ", ")))
}

func buildKBOutcome(ranked, omitted, packs []recallCand) *provenance.KBRecallInput {
	cands := make([]provenance.KBCandidateInput, 0, len(ranked)+len(omitted)+len(packs))
	for _, c := range ranked {
		cands = append(cands, provenance.KBCandidateInput{ID: c.id, Status: statusIncluded})
	}
	for _, c := range omitted {
		cands = append(cands, provenance.KBCandidateInput{ID: c.id, Status: "omitted", Reason: reasonTopN})
	}
	for _, c := range packs {
		cands = append(cands, provenance.KBCandidateInput{ID: c.id, Status: statusIncluded})
	}
	reason := ""
	if len(omitted) > 0 {
		reason = reasonTopN
	}
	return &provenance.KBRecallInput{
		Candidates: cands,
		Included:   len(ranked) + len(packs),
		Omitted:    len(omitted),
		Reason:     reason,
	}
}

// applyKBCap bounds the note and marks the rules it cut, so no candidate a cap
// removed still reads included.
func applyKBCap(ctx2 *fetchRunCtx, note string, blocks []kbNoteBlock, out *provenance.KBRecallInput) string {
	total := utf8.RuneCountInString(note)
	out.CharsTotal = total
	out.CharsIncluded = total
	if ctx2.runCfg == nil || ctx2.runCfg.resolved == nil || ctx2.runCfg.resolved.Defaults.Values.KBMaxChars == nil {
		return note
	}
	maxChars := *ctx2.runCfg.resolved.Defaults.Values.KBMaxChars
	out.Cap = &maxChars
	if total <= maxChars {
		return note
	}
	out.Truncated = true
	out.CharsIncluded = maxChars
	out.Reason = reasonCap
	markCappedCandidates(blocks, maxChars, out)
	return truncateRunes(note, maxChars)
}

// markCappedCandidates sets each candidate's status from what survived the
// cap: partially present reads truncated, absent reads omitted.
func markCappedCandidates(blocks []kbNoteBlock, maxChars int, out *provenance.KBRecallInput) {
	byID := make(map[string]*provenance.KBCandidateInput, len(out.Candidates))
	for i := range out.Candidates {
		byID[out.Candidates[i].ID] = &out.Candidates[i]
	}
	offset := utf8.RuneCountInString(kbNoteHeader)
	for _, block := range blocks {
		size := utf8.RuneCountInString(block.text)
		if cand, ok := byID[block.id]; ok {
			switch {
			case offset >= maxChars:
				cand.Status, cand.Reason = "omitted", reasonCap
			case offset+size > maxChars:
				cand.Status, cand.Reason = "truncated", reasonCap
			}
		}
		offset += size
	}
}

func truncateRunes(s string, maxRunes int) string {
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

// packRecallCands renders the matching pack rules as KB candidates: pack
// rules carry no judged counters, so they rank at the unjudged base score
// and are always included rather than competing for the store's top 3.
func packRecallCands(set *pack.Set, files []string) []recallCand {
	rules := set.RulesFor(files)
	out := make([]recallCand, 0, len(rules))
	for i := range rules {
		rule := &rules[i]
		out = append(out, recallCand{
			recallRule{
				id: rule.ID, scope: strings.Join(rule.Globs, ","),
				rule: strings.ReplaceAll(strings.TrimSpace(string(rule.Body)), newline, " "),
			},
			recallBaseScore,
			rule.Level,
			kb.PackSourcePrefix + rule.Pack + "@" + rule.PackVersion,
		})
	}
	return out
}

// clearKBRecall removes both recall stores when the run has nothing to say.
func clearKBRecall(mf, mfj string) {
	_ = storepath.Remove(mf)
	_ = storepath.Remove(mfj)
}

// recallRankedFor owns the recall pipeline: store read, active rules, scope
// matching, and the top-N rank (returning kept and omitted candidates).
func recallRankedFor(r *session, files []string) (included, omitted []recallCand, ok bool) {
	raw, ok := r.readControl(kb.File)
	if !ok || len(files) == 0 {
		return nil, nil, false
	}
	rules, ok := recallRules(r, raw)
	if !ok {
		return nil, nil, false
	}
	ranked := rankCands(matchRules(rules, files))
	if len(ranked) > numTopRules {
		return ranked[:numTopRules], ranked[numTopRules:], true
	}
	return ranked, nil, true
}

const (
	reasonTopN = "top_n"
	reasonCap  = "cap"
)

// kbNoteHeader opens every kb.txt body.
const kbNoteHeader = "# kb recall — context, never orders. Cited rules inform the review; evidence still decides.\n"

// kbNoteBlock is one rendered candidate section; the cap reads its size to
// mark exactly the rules it cut.
type kbNoteBlock struct {
	id   string
	text string
}

// renderKBNote owns the kb.txt sections, returning the cited ids in rank order:
// the store's ranked rules first, then every matching pack rule.
func renderKBNote(ranked, packs []recallCand) ([]string, []kbNoteBlock) {
	ids := make([]string, 0, len(ranked)+len(packs))
	blocks := make([]kbNoteBlock, 0, len(ranked)+len(packs))
	for _, c := range ranked {
		ids = append(ids, c.id)
		blocks = append(blocks, kbNoteBlock{c.id, fmt.Sprintf("# %s — %s — precision %d/%d\n%s\n",
			c.id, c.scope, c.hits, c.judged, strings.ReplaceAll(c.rule, newline, " "))})
	}
	for _, c := range packs {
		ids = append(ids, c.id)
		blocks = append(blocks, kbNoteBlock{c.id, fmt.Sprintf("# %s — %s — severity %s — source %s\n%s\n",
			c.id, c.scope, c.severity, c.source, strings.ReplaceAll(c.rule, newline, " "))})
	}
	return ids, blocks
}

// joinKBNote assembles the kb.txt body from its sections.
func joinKBNote(blocks []kbNoteBlock) string {
	var note strings.Builder
	note.WriteString(kbNoteHeader)
	for _, block := range blocks {
		note.WriteString(block.text)
	}
	return note.String()
}

// writeKBManifest owns the kb-recall.json write, warning and dropping it on
// failure while keeping kb.txt. Pack rows add their severity and source;
// store rows keep their historical keys.
func writeKBManifest(r *session, mfj, mf string, ranked, packs []recallCand) bool {
	all := append(append([]recallCand{}, ranked...), packs...)
	parts := make([]string, len(all))
	for i, c := range all {
		obj := jq.NewObj(keyID, c.id, "score", c.score, "hits", c.hits, "judged", c.judged)
		if c.severity != "" {
			obj.Set("severity", c.severity)
		}
		if c.source != "" {
			obj.Set("source", c.source)
		}
		parts[i] = obj.MarshalCompact()
	}
	if err := atomic.WriteFile(mfj, []byte("["+strings.Join(parts, ",")+"]\n")); err != nil {
		_ = storepath.Remove(mfj)
		r.Warn(fmt.Sprintf("kb recall manifest skipped: could not write %s (%s kept)", mfj, mf))
		return false
	}
	return true
}

// recallFiles owns the recall file list: extra paths plus the diff b-side
// paths, trimmed, deduped, sorted.
func recallFiles(dir, extra string) []string {
	var files []string
	if extra != "" {
		files = append(files, strings.Split(extra, newline)...)
	}
	files = append(files, recallDiffFiles(dir)...)
	var out []string
	for _, f := range files {
		f = strings.TrimSpace(f)
		if f == "" || f == devNullPath {
			continue
		}
		out = append(out, f)
	}
	slices.Sort(out)
	return dedupeSorted(out)
}

// recallDiffFiles owns the diff scan for usable b-side paths: the shared
// section index, empty and /dev/null headers dropped.
func recallDiffFiles(dir string) []string {
	raw, err := noblock.ReadFile(dir + suffixFullDiff)
	if err != nil {
		return nil
	}
	sections := hunks.Files(string(raw))
	var files []string
	for i := range sections {
		if p := sections[i].Path; p != "" && p != devNullPath {
			files = append(files, p)
		}
	}
	return files
}

// recallRule is one active KB row.
type recallRule struct {
	id     string
	scope  string
	rule   string
	hits   int
	judged int
}

// recallRules owns the active-row slurp: unreadable store warns and reads
// absent (callers remove both files).
func recallRules(r *session, raw []byte) ([]recallRule, bool) {
	docs, err := kb.ParseRows(raw)
	if err != nil {
		r.Warn(fmt.Sprintf("kb recall skipped: %s unreadable", kb.File))
		return nil, false
	}
	var out []recallRule
	for _, doc := range docs {
		status, _ := doc.Get(keyStatus)
		if jq.StrOf(status) != stateActive {
			continue
		}
		id, _ := doc.Get(keyID)
		scope, _ := doc.Get("scope")
		rule, _ := doc.Get("rule")
		hits, _ := doc.Get("hits")
		judged, _ := doc.Get("judged")
		out = append(out, recallRule{
			id:     jq.R(id),
			scope:  jq.R(scope),
			rule:   jq.R(rule),
			hits:   jsonInt(hits),
			judged: jsonInt(judged),
		})
	}
	return out, true
}

// atoOrZero parses a rendered JSON number, reading 0 on garbage so a
// malformed store value never blocks the recall.
func atoOrZero(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

// jsonInt reads a JSON number as an int (missing reads 0).
func jsonInt(v any) int {
	switch t := v.(type) {
	case jq.Number:
		return atoOrZero(t.String())
	case json.Number:
		return atoOrZero(t.String())
	case float64:
		return int(t)
	case int:
		return t
	case int64:
		return int(t)
	default:
		return 0
	}
}

// recallCand is one matched rule with its ranker inputs and, for a pack
// rule, the severity and source its KB row carries.
//
//nolint:govet // the embedded rule stays first so the row reads top-down
type recallCand struct {
	recallRule
	score    float64
	severity string
	source   string
}

// matchRules owns the scope-glob gate: a rule matches when any of its
// comma-separated scope globs matches any file.
func matchRules(rules []recallRule, files []string) []recallCand {
	var out []recallCand
	for _, rule := range rules {
		if ruleHit(rule.scope, files) {
			score := recallBaseScore
			if rule.judged != 0 {
				score = float64(rule.hits) / float64(rule.judged)
			}
			out = append(out, recallCand{recallRule: rule, score: score})
		}
	}
	return out
}

func ruleHit(scope string, files []string) bool {
	for g := range strings.SplitSeq(scope, ",") {
		if globHitsFiles(strings.TrimSpace(g), files) {
			return true
		}
	}
	return false
}

// globHitsFiles handles one scope glob against the file set.
func globHitsFiles(g string, files []string) bool {
	if g == "" {
		return false
	}
	for _, f := range files {
		if f != "" && scopeMatch(g, f) {
			return true
		}
	}
	return false
}

// rankCands owns the single ranker: score desc, judged desc, id asc
// (jq sort_by is stable; ties keep candidate order).
func rankCands(cands []recallCand) []recallCand {
	slices.SortStableFunc(cands, func(a, b recallCand) int {
		if a.score != b.score {
			return cmp.Compare(b.score, a.score)
		}
		if a.judged != b.judged {
			return cmp.Compare(b.judged, a.judged)
		}
		return strings.Compare(a.id, b.id)
	})
	return cands
}

func scopeMatch(pattern, path string) bool { return exclude.Match(pattern, path) }
