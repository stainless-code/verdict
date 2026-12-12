package provenance

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/untrusted"
)

// ReviewBasisCounts derives the expected Basis numbers from
// the review's own comments (rigor normalized) plus the verified count scoped
// to this run's addressed/triaged flips at now. The cited count covers only
// the kb ids that survived normalization into this run's stored entries, so
// a dropped cite never reaches the posted line; carried-over findings stay
// silent because only entries reported at now count.
func ReviewBasisCounts(review *jq.Obj, entries []any, now string) string {
	counts, cited, verified := computeBasisCounts(review, entries, now)
	return renderBasis(counts, cited, verified)
}

// FormatBasisLine formats the run's Basis counts in the labeled form shared
// with `verdict report` (`R reproduced · ... · C rules cited · V verified
// fixes`).
func FormatBasisLine(review *jq.Obj, entries []any, now string) string {
	counts, cited, verified := computeBasisCounts(review, entries, now)
	parts := make([]string, 0, len(core.RungValues)+2)
	for _, rung := range core.RungValues {
		parts = append(parts, strconv.Itoa(counts[rung])+" "+rung)
	}
	parts = append(parts, strconv.Itoa(cited)+" rules cited", strconv.Itoa(verified)+" verified fixes")
	return strings.Join(parts, " · ")
}

func computeBasisCounts(review *jq.Obj, entries []any, now string) (counts map[string]int, cited, verified int) {
	counts = map[string]int{}
	for _, c := range reviewComments(review) {
		m, ok := c.(*jq.Obj)
		if !ok {
			continue
		}
		counts[commentRigor(m)]++
	}
	return counts, len(runCited(entries, now)), runVerified(entries, now)
}

func runCited(entries []any, now string) map[string]bool {
	cited := map[string]bool{}
	for _, e := range entries {
		m, ok := e.(*jq.Obj)
		if !ok || !reportedAtNow(m, now) {
			continue
		}
		for _, id := range entryKB(m) {
			cited[id] = true
		}
	}
	return cited
}

func reportedAtNow(m *jq.Obj, now string) bool {
	histRaw, _ := m.Get("history")
	hist, ok := histRaw.([]any)
	if !ok {
		return false
	}
	for _, h := range hist {
		if hm, ok := h.(*jq.Obj); ok && reportedNow(hm, now) {
			return true
		}
	}
	return false
}

func reportedNow(hm *jq.Obj, now string) bool {
	at, _ := hm.Get("at")
	ev, _ := hm.Get("event")
	return at == now && ev == "reported"
}

func entryKB(m *jq.Obj) []string {
	raw, ok := m.Get("kb")
	if !ok || raw == nil {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, id := range arr {
		if s, ok := id.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func reviewComments(review *jq.Obj) []any {
	if review == nil {
		return nil
	}
	if c, ok := review.Get("findings"); ok {
		return jq.Elements(c)
	}
	return nil
}

func commentRigor(m *jq.Obj) string {
	rigorRaw, _ := m.Get("rigor")
	if rigorRaw == nil || rigorRaw == false {
		return rigorSaid
	}
	if s, isStr := rigorRaw.(string); isStr {
		switch s {
		case rigorReproduced, rigorRan, rigorWalked, rigorPointed, rigorSaid:
			return s
		}
	}
	return rigorPointed
}

func runVerified(entries []any, now string) int {
	verified := 0
	for _, e := range entries {
		m, ok := e.(*jq.Obj)
		if !ok {
			continue
		}
		if flippedAtNow(m, now) {
			verified++
		}
	}
	return verified
}

func flippedAtNow(m *jq.Obj, now string) bool {
	if st, _ := m.Get("status"); st != outcomeAddressed {
		return false
	}
	histRaw, _ := m.Get("history")
	hist, ok := histRaw.([]any)
	if !ok {
		return false
	}
	for _, h := range hist {
		if flipAtNow(h, now) {
			return true
		}
	}
	return false
}

func flipAtNow(h any, now string) bool {
	hm, ok := h.(*jq.Obj)
	if !ok {
		return false
	}
	if at, _ := hm.Get("at"); at != now {
		return false
	}
	ev, _ := hm.Get("event")
	return ev == "addressed" || ev == "triaged"
}

func renderBasis(counts map[string]int, cited, verified int) string {
	parts := []string{
		strconv.Itoa(counts[rigorReproduced]),
		strconv.Itoa(counts[rigorRan]),
		strconv.Itoa(counts[rigorWalked]),
		strconv.Itoa(counts[rigorPointed]),
		strconv.Itoa(counts[rigorSaid]),
		strconv.Itoa(cited),
		strconv.Itoa(verified),
	}
	return strings.Join(parts, " ")
}

var (
	basisLineRe = regexp.MustCompile(`(?m)^[ \t]*> Basis:`)
	digitRunRe  = regexp.MustCompile(`[0-9]+`)
)

// ApplyBasisLine writes the computed counts into the body's leading quote
// block: it replaces a disagreeing "> Basis:" line and inserts one when the
// body carries none. It is the only prose byte the CLI writes, and it reports
// nothing: the review document carries no body, so no agent byte is involved.
func ApplyBasisLine(expected, body string) string {
	lines := strings.Split(body, newline)
	computed := "> Basis: " + expected
	if i, found := basisLineIndex(lines); found {
		return replaceBasisLine(body, lines, i, computed, expected)
	}
	return insertBasisLine(lines, computed)
}

func basisLineIndex(lines []string) (int, bool) {
	s := &basisScan{}
	for i, line := range lines {
		if !s.inFence && strings.HasPrefix(strings.TrimSpace(line), "Basis:") && i > 0 &&
			strings.HasPrefix(strings.TrimSpace(lines[i-1]), "> Confidence:") {
			return i, true
		}
		idx, found, stop := s.visit(line, i)
		if found || stop {
			return idx, found
		}
	}
	return 0, false
}

type basisScan struct{ inFence bool }

func (s *basisScan) visit(line string, i int) (idx int, found, stop bool) {
	trimmed := strings.TrimSpace(line)
	switch {
	case trimmed == "":
		return 0, false, false
	case !strings.HasPrefix(trimmed, ">"):
		return 0, false, true
	case basisFenceLine(trimmed):
		s.inFence = !s.inFence
		return 0, false, false
	case s.inFence:
		return 0, false, false
	default:
		return i, basisLineRe.MatchString(line), false
	}
}

func leadEnd(lines []string) int {
	at := 0
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if !strings.HasPrefix(trimmed, ">") {
			break
		}
		at = i + 1
	}
	return at
}

func basisFenceLine(trimmed string) bool {
	s := strings.TrimSpace(strings.TrimPrefix(trimmed, ">"))
	return s == fencePrefix || fenceOpenLine(s)
}

func replaceBasisLine(body string, lines []string, i int, computed, expected string) string {
	nums := strings.Join(digitRunRe.FindAllString(lines[i], -1), " ")
	if nums == expected {
		return body
	}
	lines[i] = computed
	return strings.Join(lines, newline)
}

func insertBasisLine(lines []string, computed string) string {
	at := leadEnd(lines)
	if at == 0 {
		return strings.Join(lines, newline)
	}
	insert := []string{computed}
	if at < len(lines) {
		if trimmed := strings.TrimSpace(lines[at]); trimmed != "" && strings.HasPrefix(trimmed, "#") {
			insert = append(insert, "")
		}
	}
	lines = append(lines[:at], append(insert, lines[at:]...)...)
	return strings.Join(lines, newline)
}

// EvidenceBaseURL returns the blob base for GitHub bundles,
// "" otherwise.
func EvidenceBaseURL(dir, repo string) string {
	m := providerRecord(dir)
	if m == nil {
		return ""
	}
	if prov := jq.StrOf(m["provider"]); prov != "" && prov != providerGitHub {
		return ""
	}
	if url := jq.StrOf(m["url"]); url != "" {
		head, _, _ := strings.Cut(url, "/pull/")
		return untrusted.LinkURL(head)
	}
	if repo != "" {
		return untrusted.LinkURL("https://github.com/" + repo)
	}
	return ""
}

func providerRecord(dir string) map[string]any {
	raw, err := noblock.ReadFile(filepath.Join(dir, prFile))
	if err != nil {
		return nil
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return nil
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return nil
	}
	return m
}

// EvidenceLinkable reports "true" when this bundle posts to
// GitHub with a known reviewed SHA.
func EvidenceLinkable(dir, sha string) string {
	if sha == "" {
		return validationFalse
	}
	raw, err := noblock.ReadFile(filepath.Join(dir, prFile))
	if err != nil {
		return validationFalse
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return validationFalse
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return validationFalse
	}
	if prov := jq.StrOf(m["provider"]); prov != "" && prov != providerGitHub {
		return validationFalse
	}
	return core.FlagOn
}

var blobSHARe = regexp.MustCompile(`blob/[0-9a-fA-F]{7,40}/`)

// ValidateEvidenceLinks checks the evidence links: blob SHAs must name
// the reviewed commit, and long quotes stay inside collapsed details.
func ValidateEvidenceLinks(body, sha, linkable string) []string {
	var warns []string
	shas := bodySHAs(body)
	if w := checkBlobSHAs(shas, sha, linkable); w != "" {
		warns = append(warns, w)
	}
	for _, s := range mismatchedSHAs(shas, sha, linkable) {
		warns = append(warns, fmt.Sprintf("evidence link SHA '%s' differs from the reviewed SHA '%s' — keeping "+
			"body as-is (links stay pinned to the reviewed commit, never live HEAD)", s, readcommon.ShortSHA(sha)))
	}
	if longQuoteOutsideDetails(body) {
		warns = append(warns, "code quote longer than 3 lines outside collapsed details — keeping body as-is "+
			"(link-first: quote inside <details> or cut it, the link already points at the lines)")
	}
	return warns
}

func mismatchedSHAs(shas []string, sha, linkable string) []string {
	if len(shas) == 0 || linkable != core.FlagOn || sha == "" {
		return nil
	}
	var out []string
	for _, s := range shas {
		if !strings.HasPrefix(sha, s) {
			out = append(out, s)
		}
	}
	return out
}

func checkBlobSHAs(shas []string, sha, linkable string) string {
	if len(shas) == 0 {
		return ""
	}
	switch {
	case linkable != core.FlagOn:
		return "body carries GitHub blob link(s) on a non-GitHub bundle — keeping " +
			"body as-is (plain path:line degrades gracefully, blob URLs would 404)"
	case sha == "":
		return "body carries blob link(s) but the reviewed SHA is unknown — keeping body as-is"
	default:
		return ""
	}
}

func bodySHAs(body string) []string {
	seen := map[string]bool{}
	var shas []string
	for _, m := range blobSHARe.FindAllString(body, -1) {
		s := strings.TrimSuffix(strings.TrimPrefix(m, "blob/"), "/")
		if !seen[s] {
			seen[s] = true
			shas = append(shas, s)
		}
	}
	sortHex(shas)
	return shas
}

func sortHex(s []string) {
	slices.Sort(s)
}

func longQuoteOutsideDetails(body string) bool {
	st := &quoteScan{}
	for line := range strings.SplitSeq(body, "\n") {
		st.feed(line)
	}
	st.finish()
	return st.bad
}

type quoteScan struct {
	detail  int
	n       int
	inFence bool
	bad     bool
}

func (st *quoteScan) feed(line string) {
	switch {
	case strings.Contains(line, "<details"):
		st.detail++
	case strings.Contains(line, "</details>"):
		if st.detail > 0 {
			st.detail--
		}
	case line == fencePrefix || fenceOpenLine(line):
		st.toggleFence()
	default:
		if st.inFence && st.detail == 0 {
			st.n++
		}
	}
}

func (st *quoteScan) toggleFence() {
	if st.inFence {
		if st.detail == 0 && st.n > minQuoteLines {
			st.bad = true
		}
		st.inFence = false
		st.n = 0
		return
	}
	st.inFence = true
	st.n = 0
}

func (st *quoteScan) finish() {
	if st.inFence && st.detail == 0 && st.n > minQuoteLines {
		st.bad = true
	}
}

const fencePrefix = "```"

func fenceOpenLine(line string) bool {
	if line == fencePrefix {
		return true
	}
	return len(line) > len(fencePrefix) && line[:len(fencePrefix)] == fencePrefix && line[len(fencePrefix)] != '`'
}

const (
	validationFalse  = "false"
	rigorReproduced  = "reproduced"
	rigorRan         = "ran"
	rigorWalked      = "walked"
	rigorSaid        = "said"
	outcomeAddressed = "addressed"
	rigorPointed     = "pointed"
	providerGitHub   = "github"
	minQuoteLines    = 3
)
