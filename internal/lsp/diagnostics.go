package lsp

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const (
	diagnosticSource = "verdict"
	maxMessageRunes  = 160
	sigShort         = 8
	statusOpen       = "open"
	statusDeferred   = "deferred"
	quoteVerified    = "verified"
	messageSep       = " · "
	maxDocBytes      = 4 << 20
	maxDocBytesTotal = 32 << 20
)

func severityFor(severity string) int {
	switch severity {
	case "critical":
		return severityError
	case "important":
		return severityWarning
	case "informational":
		return severityInformation
	default:
		return severityHint
	}
}

func publishable(status, severity string, showDeferred bool) (int, bool) {
	switch status {
	case statusOpen:
		return severityFor(severity), true
	case statusDeferred:
		return severityHint, showDeferred
	default:
		return 0, false
	}
}

type document struct {
	bufs     map[string]*buffer
	uri      string
	physical string
	key      string
}

// buffer is one open spelling's state. LSP versions are per URI, so each
// spelling keeps its own; text is tracked only while it fits the bounds,
// and a merge may release it (keeping the version).
type buffer struct {
	text    string
	version int
	seq     uint64
	hasText bool
}

func (d *document) spelling(uri string) *buffer {
	if d.bufs == nil {
		d.bufs = map[string]*buffer{}
	}
	b := d.bufs[uri]
	if b == nil {
		b = &buffer{}
		d.bufs[uri] = b
	}
	return b
}

func (d *document) current() *buffer {
	return d.bufs[d.uri]
}

func (d *document) latest() string {
	best := ""
	for _, uri := range slices.Sorted(maps.Keys(d.bufs)) {
		if best == "" || d.bufs[uri].seq > d.bufs[best].seq {
			best = uri
		}
	}
	return best
}

func (d *document) lines() []string {
	b := d.current()
	if b == nil || !b.hasText {
		return nil
	}
	out := strings.Split(b.text, "\n")
	for i, l := range out {
		out[i] = strings.TrimSuffix(l, "\r")
	}
	return out
}

func (s *Server) rootDiagnostics(root *servedRoot, key string, docLines []string) []Diagnostic {
	state := s.states[root.ID]
	found := state.findingsFor(key)
	out := make([]Diagnostic, 0, len(found))
	for i := range found {
		severity, ok := publishable(found[i].rec.Status, found[i].rec.Severity, s.initOpts.ShowDeferred)
		if ok {
			out = append(out, diagnostic(root, state, &found[i], severity, docLines))
		}
	}
	return out
}

func (s *Server) fileDiagnostics(key, uri string, doc *document) []Diagnostic {
	var docLines []string
	if doc != nil {
		docLines = doc.lines()
	}
	physical := ""
	if doc != nil {
		physical = doc.physical
	}
	merged := diagnosticSet{seen: map[string]bool{}, out: []Diagnostic{}}
	for i := range s.roots {
		root := &s.roots[i]
		if rel, ok := s.relOf(root, uri, physical); ok {
			merged.add(s.rootDiagnostics(root, root.pathKey(rel), docLines))
		}
	}
	merged.out = append(merged.out, s.packDiagnostics(key)...)
	slices.SortFunc(merged.out, compareDiagnostics)
	return merged.out
}

type diagnosticSet struct {
	seen map[string]bool
	out  []Diagnostic
}

func (m *diagnosticSet) add(diags []Diagnostic) {
	for i := range diags {
		id := diags[i].Code + "\x00" + rangeKey(diags[i].Range)
		if !m.seen[id] {
			m.seen[id] = true
			m.out = append(m.out, diags[i])
		}
	}
}

func rangeKey(r lspRange) string {
	return strconv.Itoa(r.Start.Line) + ":" + strconv.Itoa(r.Start.Character) + "-" +
		strconv.Itoa(r.End.Line) + ":" + strconv.Itoa(r.End.Character)
}

//nolint:gocritic // slices.SortFunc fixes the by-value comparator signature
func compareDiagnostics(a, b Diagnostic) int {
	if c := cmp.Compare(a.Range.Start.Line, b.Range.Start.Line); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Range.Start.Character, b.Range.Start.Character); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Code, b.Code); c != 0 {
		return c
	}
	return cmp.Compare(a.Data.Root, b.Data.Root)
}

func diagnostic(root *servedRoot, state *bundleState, f *finding, severity int, docLines []string) Diagnostic {
	start, line := anchoredSpan(f, docLines)
	rng := lspRange{
		Start: position{Line: start - 1},
		End:   position{Line: line},
	}
	data := diagnosticData{
		Sig: f.rec.Sig, Bundle: state.bundle, Root: root.ID,
		Status: f.rec.Status, Severity: f.rec.Severity, Rigor: f.rec.Rigor,
		QuoteStatus: f.rec.Verification.Quote, Lens: f.rec.Lens, Category: f.rec.Category,
		Side: f.side, Anchor: f.anchor, Span: span{StartLine: start, Line: line},
		HunkSHA256: f.hunkSHA256, Suggestion: f.suggestion,
		Deferred: f.rec.Status == statusDeferred, Truncated: f.truncated,
	}
	if docLines != nil && line <= len(docLines) {
		data.SpanSHA256 = textHash(docLines[start-1 : line])
		if f.anchor == anchorExact {
			rng.End = position{Line: line - 1, Character: utf16Len(docLines[line-1])}
		}
	}
	if docLines != nil {
		rng = clampRange(rng, docLines)
	}
	if docLines != nil && f.hunkSHA256 != "" {
		matches := data.SpanSHA256 == f.hunkSHA256
		data.SpanMatches = &matches
	}
	return Diagnostic{
		Range:    rng,
		Severity: severity,
		Code:     f.rec.Sig,
		Source:   diagnosticSource,
		Message:  message(&f.rec),
		Data:     data,
	}
}

func anchoredSpan(f *finding, docLines []string) (int, int) {
	if f.afterDeletion && docLines != nil && f.start > fileLines(docLines) {
		last := max(fileLines(docLines), 1)
		return last, last
	}
	return f.start, f.line
}

func fileLines(lines []string) int {
	if n := len(lines); n > 0 && lines[n-1] == "" {
		return n - 1
	}
	return len(lines)
}

func clampRange(rng lspRange, lines []string) lspRange {
	last := len(lines) - 1
	end := position{Line: last, Character: utf16Len(lines[last])}
	clamp := func(p position) position {
		if p.Line > last || (p.Line == last && p.Character > end.Character) {
			return end
		}
		return p
	}
	return lspRange{Start: clamp(rng.Start), End: clamp(rng.End)}
}

func message(rec *record) string {
	first, _, _ := strings.Cut(strings.TrimSpace(rec.Body), "\n")
	text := untrusted.CapRunes(plainLine(first), maxMessageRunes)
	if text == "" {
		severity := rec.Severity
		if severity == "" {
			severity = "untagged"
		}
		text = severity + " finding " + shortSig(rec.Sig) + " at " + plainLine(rec.Locator)
	}
	if rec.Rigor != "" {
		text += messageSep + "rigor " + plainLine(rec.Rigor)
	}
	if q := rec.Verification.Quote; q != "" && q != quoteVerified {
		text += messageSep + "quote " + plainLine(q)
	}
	return text
}

func plainLine(s string) string {
	return strings.TrimSpace(visible(s))
}

func visible(s string) string {
	var b strings.Builder
	for _, c := range s {
		switch {
		case c == '\t':
			b.WriteRune(' ')
		case invisibleRune(c):
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

func invisibleRune(c rune) bool {
	switch c {
	case '\u200B', '\u200C', '\u200D', '\u2060', '\uFEFF', '\u00AD':
		return true
	}
	return core.IsLineBreak(c) || unicode.In(c, unicode.Zl, unicode.Zp, unicode.Bidi_Control)
}

func shortSig(sig string) string {
	if len(sig) > sigShort {
		return sig[:sigShort]
	}
	return sig
}

// utf16Len counts one line's UTF-16 code units: LSP's default position unit.
func utf16Len(s string) int {
	n := 0
	for _, c := range s {
		n += utf16.RuneLen(c)
	}
	return n
}

type published struct {
	uri    string
	digest string
}

func (s *Server) publishFile(key, uri string) int {
	doc := s.docs[key]
	if doc != nil {
		uri = doc.uri
	}
	return s.publish(key, uri, doc, s.fileDiagnostics(key, uri, doc))
}

func (s *Server) publish(key, uri string, doc *document, diags []Diagnostic) int {
	frames, had := s.clearMovedSpelling(key, uri)
	if len(diags) == 0 && !had {
		return frames
	}
	params := publishParams{URI: uri, Diagnostics: diags}
	if b := docBuffer(doc); b != nil {
		v := b.version
		params.Version = &v
	}
	total := len(params.Diagnostics)
	raw, ok := s.fitFrame(&params)
	if !ok {
		return frames
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if had && s.sent[key].digest == digest {
		return frames
	}
	s.logCut(uri, total, len(params.Diagnostics))
	s.writeFrame(raw)
	if len(params.Diagnostics) == 0 {
		delete(s.sent, key)
	} else {
		s.sent[key] = published{uri: uri, digest: digest}
	}
	return frames + 1
}

func (s *Server) clearMovedSpelling(key, uri string) (int, bool) {
	prior, had := s.sent[key]
	if !had || prior.uri == uri {
		return 0, had
	}
	s.notify(methodPublish, publishParams{URI: prior.uri, Diagnostics: []Diagnostic{}})
	delete(s.sent, key)
	return 1, false
}

func (s *Server) logCut(uri string, total, kept int) {
	if kept < total {
		s.logf(msgWarning, "verdict: %d diagnostics for %s exceed the frame cap; %d are published", total, uri, kept)
	}
}

func (s *Server) fitFrame(params *publishParams) ([]byte, bool) {
	raw, err := marshalNotification(methodPublish, params)
	if err != nil {
		s.logf(msgError, "verdict: marshal diagnostics: %v", err)
		return nil, false
	}
	if len(raw) <= s.lim.frameBytes {
		return raw, true
	}
	all := params.Diagnostics
	fits := func(n int) ([]byte, bool) {
		cut := append([]Diagnostic(nil), all[:n]...)
		for i := range cut {
			cut[i].Data.Truncated = true
		}
		params.Diagnostics = cut
		b, merr := marshalNotification(methodPublish, params)
		return b, merr == nil && len(b) <= s.lim.frameBytes
	}
	raw, _ = fits(longestFit(len(all), func(n int) bool { _, ok := fits(n); return ok }))
	return raw, true
}

func longestFit(total int, fits func(int) bool) int {
	lo, hi := 0, total
	for hi-lo > 1 {
		mid := lo + (hi-lo)/2
		if fits(mid) {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo
}

func (s *Server) republishAll() int {
	targets := s.publishTargets()
	keys := slices.SortedFunc(maps.Keys(targets), func(a, b string) int {
		return cmp.Compare(targets[a], targets[b])
	})
	frames := 0
	for _, key := range keys {
		frames += s.publishFile(key, targets[key])
	}
	return frames
}

func (s *Server) publishTargets() map[string]string {
	targets := map[string]string{}
	for i := range s.roots {
		root := &s.roots[i]
		for _, rel := range s.states[root.ID].pathsOrNil() {
			targets[root.fileKey(rel)] = root.uriFor(rel)
		}
	}
	s.packTargets(targets)
	for key, doc := range s.docs {
		targets[key] = doc.uri
	}
	for key, p := range s.sent {
		if _, ok := targets[key]; !ok {
			targets[key] = p.uri
		}
	}
	return targets
}

func docBuffer(doc *document) *buffer {
	if doc == nil {
		return nil
	}
	return doc.current()
}

func (s *Server) setText(b *buffer, text *string) {
	if b.hasText {
		s.docBytes -= len(b.text)
	}
	b.text, b.hasText = "", false
	if text == nil || len(*text) > maxDocBytes || s.docBytes+len(*text) > maxDocBytesTotal {
		return
	}
	b.text, b.hasText = *text, true
	s.docBytes += len(*text)
}

func (s *Server) touch(doc *document, uri string) {
	s.seq++
	doc.spelling(uri).seq = s.seq
	doc.uri = uri
}

func (s *Server) dropText(doc *document) {
	for _, b := range doc.bufs {
		s.setText(b, nil)
	}
}
