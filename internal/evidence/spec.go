package evidence

import (
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Specification checklist limits, statuses, and failure reasons.
const (
	MaxSpecItems           = 150
	DefaultSpecCoverageMin = 80
	percentScale           = 100

	SpecStatusMet      = "met"
	SpecStatusViolated = "violated"
	SpecStatusUnmet    = "unmet"
	SpecStatusNA       = "n/a"

	ReasonSpecItemUnknown        = "spec-item-unknown"
	ReasonSpecAmbiguousMarker    = "spec-item-ambiguous-marker"
	ReasonSpecAmbiguousGoal      = "spec-item-ambiguous-goal"
	ReasonSpecEvidenceNotCode    = "spec-evidence-not-code"
	ReasonSpecEvidenceMismatch   = "spec-evidence-mismatch"
	ReasonSpecEvidenceUnexpected = "spec-evidence-unexpected"

	minCodeFenceLen      = 3
	tablePipe            = "|"
	tableJoinSep         = " | "
	idSeparator          = ":"
	backtickByte         = '`'
	tildeByte            = '~'
	atxHashByte          = '#'
	maxSpecItemRunes     = 300
	minHeadingIndent     = 3
	maxHeadingLevel      = 6
	headingTrailingChars = "# \t"
)

var (
	testOutputSegments = map[string]struct{}{
		"testdata":      {},
		"fixtures":      {},
		"snapshots":     {},
		"__snapshots__": {},
	}
	testOutputExtensions = map[string]struct{}{
		".golden": {},
		".snap":   {},
		".log":    {},
	}
)

// SpecBlock is one specification source block passed to EnumerateSpecItems.
type SpecBlock struct {
	Text  string
	Index int
}

// SpecItem is one deterministic requirement enumerated from a spec block.
type SpecItem struct {
	ID         string
	Text       string
	fullText   string
	BlockIndex int
	Line       int
}

// CitationText returns the full item text a reviewer can cite, including any
// suffix omitted from the display text.
func (item *SpecItem) CitationText() string {
	if item.fullText != "" {
		return item.fullText
	}
	return item.Text
}

// SpecCheckInput is one agent-supplied check against an enumerated spec item.
type SpecCheckInput struct {
	Item         string
	Status       string
	EvidencePath string
	Quote        string
	Line         int
}

// SpecCheckResult is the verification outcome for one spec check entry.
type SpecCheckResult struct {
	ItemID      string
	Item        string
	Status      string
	Reason      string
	QuoteReason string
	Index       int
	Valid       bool
}

// SpecCoverage summarizes spec-item verification and threshold coverage.
type SpecCoverage struct {
	Items       []SpecItem
	Checks      []SpecCheckResult
	Missing     []SpecItem
	Total       int
	Covered     int
	Threshold   int
	CoverageMet bool
	Satisfied   bool
}

// EnumerateSpecItems extracts deterministic checklist items from spec blocks
// per §4.2: skips nested Markdown code fences, counts bullets, numbered items,
// and table body rows (excluding header and separator rows), absorbs indented
// continuation lines, normalizes text, deduplicates across blocks keeping the
// first <block>:<line> ID.
func EnumerateSpecItems(blocks []SpecBlock) []SpecItem {
	seen := make(map[string]struct{})
	var items []SpecItem
	for _, blk := range blocks {
		items = enumerateSpecBlock(blk, seen, items)
	}
	return items
}

// IsTestOutputPath reports whether filePath is classified as test output under
// A8b (path segment testdata, fixtures, snapshots, or __snapshots__; extension
// .golden, .snap, or .log). Test source — a _test., .test. or .spec. basename,
// or a test, tests or __tests__ segment — is code evidence, as are docs and
// examples: a spec item that asks for a regression test has to be satisfiable
// by the test the review added.
func IsTestOutputPath(filePath string) bool {
	if filePath == "" {
		return false
	}
	norm := strings.ToLower(strings.ReplaceAll(filePath, "\\", "/"))
	if hasDeniedSegment(norm) {
		return true
	}
	return hasDeniedExtension(path.Base(norm))
}

func hasDeniedSegment(norm string) bool {
	for seg := range strings.SplitSeq(norm, "/") {
		if _, denied := testOutputSegments[seg]; denied {
			return true
		}
	}
	return false
}

func hasDeniedExtension(base string) bool {
	if base == "." || base == "/" {
		return false
	}
	_, denied := testOutputExtensions[path.Ext(base)]
	return denied
}

// MeetsSpecCoverage reports whether covered/total meets minPercent using exact
// integer cross-multiplication (covered*100 >= minPercent*total). Zero items
// passes vacuously.
func MeetsSpecCoverage(covered, total, minPercent int) bool {
	if total == 0 {
		return true
	}
	return covered*percentScale >= minPercent*total
}

// VerifySpecChecks matches agent spec checks against enumerated items, verifies
// code evidence for met and violated entries with A2 and A8b, and evaluates
// coverage against minPercent.
func VerifySpecChecks(idx *DiffIndex, items []SpecItem, checks []SpecCheckInput, minPercent int) SpecCoverage {
	keys := specItemKeys(items)

	results := make([]SpecCheckResult, len(checks))
	covered := make(map[string]struct{}, len(items))
	allValid := true
	for i, chk := range checks {
		item, reason := keys.match(chk.Item)
		res := verifyOneSpecCheck(idx, item, reason, i, chk)
		results[i] = res
		if !res.Valid {
			allValid = false
			continue
		}
		covered[res.ItemID] = struct{}{}
	}

	missing := missingSpecItems(items, covered)
	total := len(items)
	coveredCount := total - len(missing)
	covMet := MeetsSpecCoverage(coveredCount, total, minPercent)

	return SpecCoverage{
		Items:       slicesClone(items),
		Checks:      results,
		Missing:     missing,
		Total:       total,
		Covered:     coveredCount,
		Threshold:   minPercent,
		CoverageMet: covMet,
		Satisfied:   covMet && allValid,
	}
}

type specAlias struct {
	item   *SpecItem
	capped bool
}

type specItemIndex struct {
	exact   map[string]*SpecItem
	aliases map[string]specAlias
}

func specItemKeys(items []SpecItem) specItemIndex {
	keys := specItemIndex{
		exact:   make(map[string]*SpecItem, len(items)),
		aliases: make(map[string]specAlias, len(items)),
	}
	for i := range items {
		item := &items[i]
		text := item.CitationText()
		keys.exact[text] = item
		keys.addAlias(text, item, false)
		if item.fullText != "" {
			keys.addAlias(normalizeLine(item.Text), item, true)
		}
	}
	return keys
}

func (keys specItemIndex) addAlias(text string, item *SpecItem, capped bool) {
	key := stripSpecMarker(text)
	alias, exists := keys.aliases[key]
	if exists && alias.item != item {
		item = nil
	}
	keys.aliases[key] = specAlias{item: item, capped: capped || alias.capped}
}

func (keys specItemIndex) match(citation string) (*SpecItem, string) {
	text := normalizeLine(citation)
	if item := keys.exact[text]; item != nil {
		return item, ""
	}
	alias, exists := keys.aliases[stripSpecMarker(text)]
	switch {
	case !exists:
		return nil, ReasonSpecItemUnknown
	case alias.item != nil:
		return alias.item, ""
	case alias.capped:
		return nil, ReasonSpecAmbiguousGoal
	default:
		return nil, ReasonSpecAmbiguousMarker
	}
}

// SpecItemKey is a citation without its list marker and extra spaces, and the
// number of a numbered one. Any marker is optional, so only two different
// numbers tell two items with the same words apart.
func SpecItemKey(citation string) (key, number string) {
	text := normalizeLine(citation)
	if isNumberedItem(text) {
		number = text[:strings.IndexAny(text, ".)")]
	}
	return stripSpecMarker(text), number
}

func stripSpecMarker(text string) string {
	if heading, ok := atxHeadingText(text); ok && heading != "" {
		return heading
	}
	if isNumberedItem(text) {
		return text[strings.IndexAny(text, ".)")+2:]
	}
	if !isBulletItem(text) {
		return text
	}
	text = text[2:]
	for _, checkbox := range []string{"[ ] ", "[x] ", "[X] "} {
		if rest, ok := strings.CutPrefix(text, checkbox); ok {
			return rest
		}
	}
	return text
}

func verifyOneSpecCheck(idx *DiffIndex, item *SpecItem, matchReason string, index int, chk SpecCheckInput) SpecCheckResult {
	if item == nil {
		return SpecCheckResult{
			Index:  index,
			Item:   chk.Item,
			Status: chk.Status,
			Reason: matchReason,
		}
	}
	reason, quoteReason := specEvidenceFailure(idx, chk)
	return SpecCheckResult{
		Index:       index,
		ItemID:      item.ID,
		Item:        item.Text,
		Status:      chk.Status,
		Reason:      reason,
		QuoteReason: quoteReason,
		Valid:       reason == "",
	}
}

func specEvidenceFailure(idx *DiffIndex, chk SpecCheckInput) (string, string) {
	if chk.Status == SpecStatusNA || chk.Status == SpecStatusUnmet {
		if hasSpecEvidence(chk) {
			return ReasonSpecEvidenceUnexpected, ReasonSpecEvidenceUnexpected
		}
		return "", ""
	}
	df, pathReason := idx.File(chk.EvidencePath)
	if pathReason != "" {
		return ReasonSpecEvidenceNotCode, pathReason
	}
	if specEvidenceNotCode(chk.EvidencePath, df) {
		return ReasonSpecEvidenceNotCode, ReasonSpecEvidenceNotCode
	}
	qr := MatchQuote(idx, QuoteRequest{
		Path:  chk.EvidencePath,
		Line:  chk.Line,
		Quote: chk.Quote,
		Side:  SideRight,
	})
	if !qr.Verified() {
		return ReasonSpecEvidenceMismatch, qr.Reason
	}
	return "", ""
}

func specEvidenceNotCode(cited string, df *DiffFile) bool {
	return IsTestOutputPath(cited) || IsTestOutputPath(df.Canonical) || IsTestOutputPath(df.OldPath)
}

func hasSpecEvidence(chk SpecCheckInput) bool {
	return chk.EvidencePath != "" || chk.Quote != "" || chk.Line != 0
}

// UngradedItems are the items none of the citations names.
func UngradedItems(items []SpecItem, citations []string) []SpecItem {
	keys := specItemKeys(items)
	graded := make(map[string]struct{}, len(items))
	for _, citation := range citations {
		if item, _ := keys.match(citation); item != nil {
			graded[item.ID] = struct{}{}
		}
	}
	return missingSpecItems(items, graded)
}

func missingSpecItems(items []SpecItem, covered map[string]struct{}) []SpecItem {
	var missing []SpecItem
	for _, item := range items {
		if _, ok := covered[item.ID]; !ok {
			missing = append(missing, item)
		}
	}
	return missing
}

func slicesClone(items []SpecItem) []SpecItem {
	if len(items) == 0 {
		return nil
	}
	out := make([]SpecItem, len(items))
	copy(out, items)
	return out
}

type specFence struct {
	length int
	char   byte
	open   bool
}

func enumerateSpecBlock(blk SpecBlock, seen map[string]struct{}, items []SpecItem) []SpecItem {
	cleaned := strings.ReplaceAll(strings.ReplaceAll(blk.Text, crlfSeq, diffNewline), zeroWidthSpace, "")
	if cleaned == "" {
		return items
	}
	lines := strings.Split(strings.TrimSuffix(cleaned, diffNewline), diffNewline)
	before := len(items)
	var scan specScan
	for i := 0; i < len(lines); {
		text, nextIdx := scan.item(lines, i)
		items = appendSpecItem(items, seen, blk.Index, i+1, text)
		i = nextIdx
	}
	if len(items) > before {
		return items
	}
	text, line := blockGoal(lines)
	items = appendSpecItem(items, seen, blk.Index, line, text)
	if len(items) > before {
		goal := &items[before]
		if display := capSpecRunes(text); display != text {
			goal.Text, goal.fullText = display, text
		}
	}
	return items
}

func blockGoal(lines []string) (string, int) {
	if text, line := blockHeading(lines); text != "" {
		return text, line
	}
	return blockProse(lines)
}

func blockHeading(lines []string) (string, int) {
	text, line := "", 0
	(&goalScan{}).each(lines, func(i int, ln string) bool {
		if heading, ok := atxHeadingText(ln); ok {
			text, line = heading, i+1
			return false
		}
		return true
	})
	return text, line
}

func blockProse(lines []string) (string, int) {
	text, line := "", 0
	(&goalScan{}).each(lines, func(i int, ln string) bool {
		if normalized := normalizeLine(ln); normalized != "" {
			text, line = normalized, i+1
			return false
		}
		return true
	})
	return text, line
}

type goalScan struct{ scan specScan }

func (g *goalScan) each(lines []string, visit func(i int, ln string) bool) {
	for i := 0; i < len(lines); {
		if _, next, done := g.scan.table(lines, i); done {
			i = next
			continue
		}
		if isBlockquoteLine(lines[i]) {
			i++
			continue
		}
		if !visit(i, lines[i]) {
			return
		}
		i++
	}
}

func atxHeadingText(ln string) (string, bool) {
	trimmed := strings.TrimLeft(ln, asciiSpace)
	if len(ln)-len(trimmed) > minHeadingIndent {
		return "", false
	}
	hashes := countLeadingByte(trimmed, atxHashByte)
	if hashes == 0 || hashes > maxHeadingLevel {
		return "", false
	}
	rest := trimmed[hashes:]
	if rest != "" && !strings.HasPrefix(rest, asciiSpace) && !strings.HasPrefix(rest, "\t") {
		return "", false
	}
	return strings.TrimRight(normalizeLine(rest), headingTrailingChars), true
}

func capSpecRunes(s string) string {
	if utf8.RuneCountInString(s) <= maxSpecItemRunes {
		return s
	}
	runes := 0
	for idx := range s {
		if runes == maxSpecItemRunes {
			return s[:idx]
		}
		runes++
	}
	return s
}

type specScan struct {
	fence   specFence
	inTable bool
}

func (s *specScan) item(lines []string, i int) (string, int) {
	ln := lines[i]
	if isBlockquoteLine(ln) {
		return "", i + 1
	}
	if text, next, done := s.table(lines, i); done {
		return text, next
	}
	if isBulletItem(ln) || isNumberedItem(ln) {
		return collectListItem(lines, i)
	}
	return "", i + 1
}

func (s *specScan) table(lines []string, i int) (string, int, bool) {
	ln := lines[i]
	if s.fence.step(ln) {
		s.inTable = false
		return "", i + 1, true
	}
	if s.inTable && isTableBodyRow(ln) {
		return formatTableRow(ln), i + 1, true
	}
	s.inTable = isTableHeader(lines, i)
	if s.inTable {
		return "", i + 2, true
	}
	return "", i, false
}

func isBlockquoteLine(ln string) bool {
	return strings.HasPrefix(strings.TrimLeft(ln, asciiSpace), ">")
}

func isTableHeader(lines []string, i int) bool {
	if !strings.Contains(lines[i], tablePipe) {
		return false
	}
	return i+1 < len(lines) && isTableSeparator(lines[i+1])
}

func isTableBodyRow(ln string) bool {
	return strings.Contains(ln, tablePipe) && !isTableSeparator(ln)
}

func (f *specFence) step(ln string) bool {
	if f.open {
		if isClosingFence(ln, f.char, f.length) {
			f.open = false
		}
		return true
	}
	if ch, n, ok := openingFence(ln); ok {
		f.open = true
		f.char = ch
		f.length = n
		return true
	}
	return false
}

func collectListItem(lines []string, startIdx int) (string, int) {
	parts := []string{normalizeLine(lines[startIdx])}
	nextIdx := startIdx + 1
	for nextIdx < len(lines) && isContinuationLine(lines[nextIdx]) {
		parts = append(parts, normalizeLine(lines[nextIdx]))
		nextIdx++
	}
	return normalizeLine(strings.Join(parts, asciiSpace)), nextIdx
}

func appendSpecItem(items []SpecItem, seen map[string]struct{}, blockIdx, lineNo int, text string) []SpecItem {
	if text == "" {
		return items
	}
	if _, dup := seen[text]; dup {
		return items
	}
	seen[text] = struct{}{}
	return append(items, SpecItem{
		ID:         strconv.Itoa(blockIdx) + idSeparator + strconv.Itoa(lineNo),
		Text:       text,
		BlockIndex: blockIdx,
		Line:       lineNo,
	})
}

func isContinuationLine(ln string) bool {
	if ln == "" || (ln[0] != ' ' && ln[0] != '\t') {
		return false
	}
	if strings.TrimSpace(ln) == "" {
		return false
	}
	if _, _, ok := openingFence(ln); ok {
		return false
	}
	return !isBulletItem(ln) && !isNumberedItem(ln) && !isTableSeparator(ln)
}

func openingFence(ln string) (byte, int, bool) {
	trimmed := strings.TrimLeft(ln, " \t")
	if len(trimmed) < minCodeFenceLen {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != backtickByte && ch != tildeByte {
		return 0, 0, false
	}
	n := countLeadingByte(trimmed, ch)
	if n < minCodeFenceLen {
		return 0, 0, false
	}
	if ch == backtickByte && strings.ContainsRune(trimmed[n:], rune(backtickByte)) {
		return 0, 0, false
	}
	return ch, n, true
}

func isClosingFence(ln string, ch byte, minLen int) bool {
	trimmed := strings.TrimLeft(ln, " \t")
	n := countLeadingByte(trimmed, ch)
	if n < minLen {
		return false
	}
	return strings.TrimSpace(trimmed[n:]) == ""
}

func countLeadingByte(s string, b byte) int {
	n := 0
	for n < len(s) && s[n] == b {
		n++
	}
	return n
}

func isBulletItem(ln string) bool {
	trimmed := strings.TrimLeftFunc(ln, unicode.IsSpace)
	if len(trimmed) < 2 {
		return false
	}
	switch trimmed[0] {
	case '-', '*', '+':
	default:
		return false
	}
	return hasSpaceThenContent(trimmed[1:])
}

func isNumberedItem(ln string) bool {
	trimmed := strings.TrimLeftFunc(ln, unicode.IsSpace)
	digits := 0
	for digits < len(trimmed) && trimmed[digits] >= asciiDigitMin && trimmed[digits] <= asciiDigitMax {
		digits++
	}
	if digits == 0 || digits >= len(trimmed) {
		return false
	}
	if trimmed[digits] != '.' && trimmed[digits] != ')' {
		return false
	}
	return hasSpaceThenContent(trimmed[digits+1:])
}

func hasSpaceThenContent(s string) bool {
	if s == "" {
		return false
	}
	afterSpace := strings.TrimLeftFunc(s, unicode.IsSpace)
	return len(afterSpace) < len(s) && afterSpace != ""
}

func isTableSeparator(ln string) bool {
	hasDash := false
	hasPipe := false
	for _, r := range ln {
		switch {
		case r == '-':
			hasDash = true
		case r == '|':
			hasPipe = true
		case r == ':' || unicode.IsSpace(r):
		default:
			return false
		}
	}
	return hasDash && hasPipe
}

func formatTableRow(ln string) string {
	trimmed := strings.TrimSpace(ln)
	trimmed = strings.TrimPrefix(trimmed, tablePipe)
	trimmed = strings.TrimSuffix(trimmed, tablePipe)
	parts := strings.Split(trimmed, tablePipe)
	hasContent := false
	for i, p := range parts {
		parts[i] = normalizeLine(p)
		if parts[i] != "" {
			hasContent = true
		}
	}
	if !hasContent {
		return ""
	}
	return normalizeLine(strings.Join(parts, tableJoinSep))
}
