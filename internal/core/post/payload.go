package postcore

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/core/reviewdoc"
	"github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/overrides"
	"github.com/stainless-code/verdict/internal/provenance"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const paragraphBreak = "\n\n"

var evRefRe = regexp.MustCompile(`\]\[ev-(\d+)\]`)

// finalizeBody renders the settled body once all banners and approval
// decisions are known, splits at the hosting limit with per-part `[ev-N]`
// definitions, and appends the canonical footer.
func (st *state) finalizeBody() {
	if renderIn := st.merged.RenderInput; renderIn != nil {
		renderIn.Banners = append([]string{}, st.banners...)
		renderIn.Approval = st.merged.Approval
		body := reviewdoc.Render(renderIn)
		body = recordcore.AppendCoverageLine(body, st.merged.Coverage)
		body = st.splitPreFooter(body)
		opts := recordcore.FooterOpts(&st.req.Effective, st.req.Forces, st.req.RootPath(),
			st.dir, overrides.At(st.controls.OverridesDir()))
		body = recordcore.ApplyFooter(body, opts, st.warn)
		st.body = body
		st.merged.Body = body
		st.merged.Marker = recordcore.BodyMarker(body)
	}
}

func (st *state) buildPayloads() {
	kept, sigs := recordcore.PublicComments(st.merged.Entries, st.merged.Kept, st.merged.KeptSigs)
	st.comments = buildPostComments(kept, sigs)
	st.embedded = countEmbedded(kept)
	st.payloads = []string{postPayload(st.body, st.event, commitIDValue(st.commitID), st.comments)}
	n := len(st.extraParts) + 1
	for i, extra := range st.extraParts {
		st.payloads = append(st.payloads, postPayload(
			splitFollowHead(i+2, n)+extra, eventComment, commitIDValue(st.commitID), []any{}))
	}
	st.phash = contentDigest(strings.Join(append([]string{st.body}, st.extraParts...), "\n"), st.commitID, st.comments)
	// marked is the first comment exactly as a real post sends it: the body and
	// the hidden review marker. A dry run builds it too, so the digest a preview
	// pins is taken over the final payloads, never over the body before the
	// marker is appended.
	st.marked = st.body + paragraphBreak + fmt.Sprintf(reviewMarkerFormat, st.phash, st.commitID)
	if !st.flags.DryRun {
		st.body = st.marked
		st.payloads[0] = postPayload(st.body, st.event, commitIDValue(st.commitID), st.comments)
	}
	final := append([]string{postPayload(st.marked, st.event, commitIDValue(st.commitID), st.comments)}, st.payloads[1:]...)
	st.postedHash = payloadsDigest(final)
	st.payload = st.payloads[0]
}

func postPayload(body any, event string, commitID any, comments []any) string {
	obj := jq.NewObj(
		"body", body,
		"event", event,
		"commit_id", commitID,
		"comments", comments,
	)
	if body == nil {
		obj.Delete("body")
	}
	return obj.MarshalPretty()
}

func commitIDValue(commitID string) any {
	if commitID == "" {
		return nil
	}
	return commitID
}

// hostingBodyLimit caps one posted review body at GitHub's 65,536-byte limit.
const hostingBodyLimit = 65536

const maxSplitParts = 999

var splitNoteReserve = max(len(splitFirstNote(maxSplitParts+1)), len(splitFollowHead(maxSplitParts, maxSplitParts)))

const paraSep = paragraphBreak

func splitFirstNote(n int) string {
	return fmt.Sprintf("\n\n> ⚠️ Note: this review continues in %d follow-up "+
		"comment(s) below (split at the 65,536-char hosting limit).", n-1)
}

func splitFollowHead(k, n int) string {
	return fmt.Sprintf("> ℹ️ Note: review body continued (part %d/%d — split "+
		"at the 65,536-char hosting limit; see findings.json for the full text).\n\n", k, n)
}

func (st *state) splitPreFooter(body string) string {
	st.extraParts = nil
	block, ferr := provenance.RenderFooter(recordcore.FooterOpts(
		&st.req.Effective, st.req.Forces, st.req.RootPath(), st.dir, overrides.At(st.controls.OverridesDir())))
	if ferr != nil {
		block = ""
	}
	sep := ""
	if block != "" {
		sep = paragraphBreak
	}
	part1Reserve := len(sep) + len(block) + reviewMarkerReserve
	if len(body)+part1Reserve <= hostingBodyLimit {
		return body
	}
	budget := max(hostingBodyLimit-part1Reserve-splitNoteReserve, 1)
	content, defs := extractLinkDefs(body)
	parts := splitBodyWithLinks(content, defs, budget)
	if len(parts) <= 1 {
		return body
	}
	st.extraParts = parts[1:]
	head := parts[0] + splitFirstNote(len(parts))
	st.warn(fmt.Sprintf("body exceeds the 65,536-char hosting limit — split into %d "+
		"review comments (%d chars kept in the first)", len(parts), len(head)))
	return head
}

func splitBody(text string, budget int) []string {
	return splitBodyWithLinks(text, nil, budget)
}

type splitAcc struct {
	defs   map[int]string
	refs   map[int]bool
	cur    strings.Builder
	parts  []string
	budget int
}

func (a *splitAcc) add(chunk string) {
	cRefs := referencedLinkIDs(chunk, a.defs)
	sep := ""
	if a.cur.Len() > 0 {
		sep = paraSep
	}
	if a.cur.Len() > 0 && a.cur.Len()+len(sep)+len(chunk)+mergedDefsLen(a.refs, cRefs, a.defs) > a.budget {
		a.flush()
		sep = ""
	}
	a.cur.WriteString(sep)
	a.cur.WriteString(chunk)
	for _, id := range cRefs {
		a.refs[id] = true
	}
}

func (a *splitAcc) flush() {
	if a.cur.Len() == 0 {
		return
	}
	a.parts = append(a.parts, finishSplitPart(a.cur.String(), a.refs, a.defs))
	a.cur.Reset()
	a.refs = map[int]bool{}
}

func splitBodyWithLinks(text string, defs map[int]string, budget int) []string {
	budget = max(budget, 1)
	if len(defs) == 0 && len(text) <= budget {
		return []string{text}
	}
	acc := splitAcc{defs: defs, refs: map[int]bool{}, budget: budget}
	for _, c := range bodyChunksWithLinks(text, defs, budget) {
		acc.add(c)
	}
	acc.flush()
	return acc.parts
}

// bodyChunksWithLinks splits text into the chunks a part may hold. A block of
// [untrusted.Blocks] is one chunk candidate, so a part boundary lands inside a
// fence, a comment, or a <details> region only when the region alone exceeds
// the budget.
func bodyChunksWithLinks(text string, defs map[int]string, budget int) []string {
	var out []string
	for _, unit := range untrusted.Blocks(text) {
		out = append(out, unitChunks(unit, defs, budget)...)
	}
	return out
}

// unitChunks cuts one oversized block so that each piece, with the link
// definitions it references, fits the budget and reads on its own as it did in
// the block.
func unitChunks(unit string, defs map[int]string, budget int) []string {
	return untrusted.Split(unit, func(piece string) bool {
		return len(piece)+defsLen(referencedLinkIDs(piece, defs), defs) <= budget
	})
}

func extractLinkDefs(body string) (string, map[int]string) {
	// Whole blocks only: a line inside a fence that spells a definition is code
	// and stays where it is.
	var kept []string
	defs := map[int]string{}
	for _, p := range untrusted.Blocks(body) {
		if parsed, ok := parseLinkDefBlock(p); ok {
			maps.Copy(defs, parsed)
			continue
		}
		kept = append(kept, p)
	}
	if len(defs) == 0 {
		return body, nil
	}
	return strings.Join(kept, paraSep), defs
}

func parseLinkDefBlock(para string) (map[int]string, bool) {
	if para == "" {
		return nil, false
	}
	out := map[int]string{}
	for line := range strings.SplitSeq(para, newline) {
		id, ok := parseLinkDefLine(line)
		if !ok {
			return nil, false
		}
		out[id] = line
	}
	return out, len(out) > 0
}

func parseLinkDefLine(line string) (int, bool) {
	rest, ok := strings.CutPrefix(line, "[ev-")
	if !ok {
		return 0, false
	}
	numStr, _, ok := strings.Cut(rest, "]: ")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(numStr)
	return n, err == nil && n > 0
}

func referencedLinkIDs(s string, defs map[int]string) []int {
	if len(defs) == 0 || !strings.Contains(s, "][ev-") {
		return nil
	}
	seen := map[int]bool{}
	var ids []int
	for _, m := range evRefRe.FindAllStringSubmatch(s, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil || seen[n] || defs[n] == "" {
			continue
		}
		seen[n] = true
		ids = append(ids, n)
	}
	slices.Sort(ids)
	return ids
}

func mergedDefsLen(existing map[int]bool, add []int, defs map[int]string) int {
	if len(defs) == 0 || (len(existing) == 0 && len(add) == 0) {
		return 0
	}
	ids := make([]int, 0, len(existing)+len(add))
	for id := range existing {
		ids = append(ids, id)
	}
	for _, id := range add {
		if !existing[id] {
			ids = append(ids, id)
		}
	}
	return defsLen(ids, defs)
}

func defsLen(ids []int, defs map[int]string) int {
	if len(ids) == 0 {
		return 0
	}
	total := len(paraSep)
	for i, id := range ids {
		if i > 0 {
			total++
		}
		total += len(defs[id])
	}
	return total
}

func finishSplitPart(content string, refs map[int]bool, defs map[int]string) string {
	if len(refs) == 0 || len(defs) == 0 {
		return content
	}
	ids := make([]int, 0, len(refs))
	for id := range refs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	lines := make([]string, 0, len(ids))
	for _, id := range ids {
		lines = append(lines, defs[id])
	}
	return content + paraSep + strings.Join(lines, newline)
}

func buildPostComments(kept []any, sigs []string) []any {
	out := make([]any, 0, len(kept))
	for i, c := range kept {
		m, ok := c.(*jq.Obj)
		if !ok || m == nil {
			continue
		}
		sig := ""
		if i < len(sigs) {
			sig = sigs[i]
		}
		out = append(out, projectComment(m, sig))
	}
	return out
}

func projectComment(m *jq.Obj, sig string) *jq.Obj {
	out := jq.NewObj()
	for _, k := range []string{fieldPath, fieldLine, "side", fieldBody, fieldStartLine} {
		if v, has := m.Get(k); has && v != nil {
			out.Set(k, v)
		}
	}
	composeBody(out, m)
	if line := readcommon.SourcesLine(m); line != "" {
		body, _ := out.Get(fieldBody)
		out.Set(fieldBody, jq.R(body)+paragraphBreak+line)
	}
	if sig != "" {
		body, _ := out.Get(fieldBody)
		out.Set(fieldBody, jq.R(jq.Alt(body, ""))+paragraphBreak+threadscore.FindingMarker(sig))
	}
	return out
}

// composeBody sets the comment's Markdown from the finding's claim and
// suggestion.
func composeBody(out, m *jq.Obj) {
	claim, claimed := out.Get(fieldBody)
	sugg, _ := m.Get(fieldSuggestion)
	code := jq.R(jq.Alt(sugg, ""))
	// A false body stays false: the host refuses it, and no text is lost.
	if code != "" || (claimed && claim != false) {
		out.Set(fieldBody, threadscore.CommentBody(jq.R(jq.Alt(claim, "")), code))
	}
}

func countEmbedded(kept []any) int {
	n := 0
	for _, c := range kept {
		m, ok := c.(*jq.Obj)
		if !ok || m == nil {
			continue
		}
		sugg, _ := m.Get(fieldSuggestion)
		if jq.R(jq.Alt(sugg, "")) != "" {
			n++
		}
	}
	return n
}

func splitNote(st *state) string {
	if len(st.payloads) <= 1 {
		return ""
	}
	return fmt.Sprintf(" (split into %d review comments at the hosting limit)", len(st.payloads))
}

func postCommentKeys(comments []any) string {
	if len(comments) == 0 {
		return ""
	}
	m, ok := comments[0].(*jq.Obj)
	if !ok || m == nil {
		return ""
	}
	return strings.Join(m.Keys, ",")
}

// previewTag leads each line of a dry-run preview block that carries text
// verdict did not write.
const previewTag = "  | "

func (st *state) previewDryRun(footerText string) {
	st.human(core.Msgf("dry-run: payload NOT posted. body chars: "+
		"%s%s, payload comment keys: %s", strconv.Itoa(len(st.body)), splitNote(st), postCommentKeys(st.comments)))
	if footerText != "" {
		// The footer renders the repository's attribution template, so each of
		// its lines is tagged: none can stand as an `error:` line of its own.
		st.human("footer preview:\n" + strings.TrimSuffix(untrusted.Passthrough(previewTag, footerText), "\n"))
	}
	if st.diagram.State != "absent" {
		st.human(core.Msgf("diagram: %s — %s", st.diagram.State, st.diagram.Detail))
	}
	if st.summary != nil {
		st.human(core.Msgf("%s", formatSummaryDryRun(st.summary)))
	}
}

func (st *state) dryRunResponse(ctx context.Context) (*Response, *core.RefusalError) {
	if st.summaryMode() == summaryComment {
		sum, ref := st.planSummary(ctx)
		if ref != nil {
			return nil, st.withWarnings(ref)
		}
		st.summary = sum
	}
	footerText, ferr := provenance.RenderFooter(recordcore.FooterOpts(
		&st.req.Effective, st.req.Forces, st.req.RootPath(), st.dir, overrides.At(st.controls.OverridesDir())))
	if ferr != nil {
		footerText = ""
	}
	var footerVal any
	if footerText != "" {
		footerVal = footerText
	}
	payloadHash := ""
	if st.req.JSONMode {
		payloadHash = st.phash
	} else {
		st.previewDryRun(footerText)
		st.printProvenanceTable()
	}
	payload, _, _ := st.floorPayload()
	nOpen, nDeferred, nAddressed := postCounts(payload)
	data := &core.PostData{
		Verification: st.merged.Verification,
		Withheld:     st.withholdingSummary(),
		DryRun:       true,
		Event:        st.event,
		CommitID:     st.commitID,
		Body: core.PostBody{
			Marker:  st.merged.Marker,
			Footer:  footerVal,
			Diagram: postDiagramValue(&st.diagram),
		},
		Anchors:     core.AnchorsSummary{Kept: st.merged.NKept, Moved: st.merged.NMoved},
		Suggestions: core.Suggestions{Embedded: st.embedded},
		Findings: core.PostFindings{
			Open: nOpen, Deferred: nDeferred, Addressed: nAddressed, File: st.findingsFile,
		},
		Items:            typedPostItems(payload),
		Coverage:         st.merged.Coverage.Receipt(),
		Summary:          st.summary,
		Confidence:       intOrNilPost(st.merged.Confidence),
		SecuritySummary:  strOrNilPost(st.merged.Security),
		Risk:             st.merged.Risk,
		PayloadHash:      payloadHash,
		Validation:       st.validationData(),
		ItemsRaw:         recordcore.EnvelopeItems(payload),
		RenderedComments: st.renderedComments(),
		RenderedHash:     st.postedHash,
	}
	prov := decodeProvenanceTyped(st.req.RootPath(), st.dir)
	if prov != nil {
		data.Provenance = *prov
	}
	st.applyProvenance(data)
	return &Response{
		Repo: st.req.Repo, Pr: st.req.Pr, At: st.now,
		Data:     data,
		Warnings: st.warnings,
		Next:     "payload NOT posted (dry-run)",
	}, nil
}

// RenderPostEnvelope builds the `post --json` envelope from a finished
// response. The CLI prints through this function and the tests decode the same
// bytes, so a change to the argument list moves both instead of letting a test
// render an approximation the CLI never emits.
func RenderPostEnvelope(resp *Response) *jq.Obj {
	return core.RenderEnvelope("post", resp.Repo, resp.Pr, resp.At, resp.Next,
		resp.Warnings, resp.Data.Wire(), nil)
}
