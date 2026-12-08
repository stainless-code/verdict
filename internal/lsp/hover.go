package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core/query"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/untrusted"
)

// Bounds on what one hover or code action request renders.
const (
	maxFindingsPerRequest = 8
	maxHoverBodyRunes     = 2000
	maxHoverQuoteRunes    = 1500
	maxHoverFieldRunes    = 200
	minFence              = 3
	newline               = "\n"
	paragraphBreak        = "\n\n"
)

// shownFinding is one diagnostic a request touches, with its stored finding.
type shownFinding struct {
	finding *query.Finding
	diag    Diagnostic
	root    servedRoot
}

// findingsAt reads the findings behind the diagnostics of one file that match
// keeps: what is on screen, then the store's current record of each. It reports
// the diagnostics left out by the per-request bound.
func (s *Server) findingsAt(ctx context.Context, uri string, keep func(lspRange) bool) ([]shownFinding, int) {
	s.stateMu.Lock()
	diags := s.fileDiagnostics(uri, s.docs[s.uriKeys[uri]])
	roots := s.rootsSnapshot()
	layer := s.layer
	s.stateMu.Unlock()
	var out []shownFinding
	left := 0
	for i := range diags {
		switch {
		case ctx.Err() != nil:
			return nil, 0
		case !keep(diags[i].Range):
		case len(out) == maxFindingsPerRequest:
			left++
		default:
			if found := s.readFinding(ctx, layer, &diags[i]); found != nil {
				out = append(out, shownFinding{finding: found, diag: diags[i], root: rootIn(roots, diags[i].Data.Root)})
			}
		}
	}
	return out, left
}

// readFinding is the stored finding behind one diagnostic. A finding the store
// no longer holds is skipped; one that cannot be read is logged and skipped.
func (s *Server) readFinding(ctx context.Context, layer ReadModel, diag *Diagnostic) *query.Finding {
	data := &diag.Data
	found, err := layer.Finding(ctx, data.Root, data.Bundle, data.Sig)
	switch {
	case err == nil:
		return found
	case ctx.Err() == nil && !errors.Is(err, query.ErrNotFound):
		s.logf(msgWarning, "verdict: finding %s in %s cannot be read: %v", shortSig(data.Sig), data.Bundle, err)
	}
	return nil
}

// rootIn is the root a diagnostic names, which the snapshot it came from
// holds.
func rootIn(roots []servedRoot, id string) servedRoot {
	for i := range roots {
		if roots[i].ID == id {
			return roots[i]
		}
	}
	return servedRoot{}
}

// handleHover answers the findings under the cursor, or null.
func (s *Server) handleHover(ctx context.Context, msg *rpcMessage) {
	var params hoverParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		s.writeError(msg.ID, rpcInvalidParams, "invalid hover params: "+err.Error(), nil)
		return
	}
	shown, left := s.findingsAt(ctx, params.TextDocument.URI, func(r lspRange) bool {
		return covers(r, params.Position)
	})
	if ctx.Err() != nil {
		s.writeError(msg.ID, rpcRequestCancelled, "request canceled", nil)
		return
	}
	if len(shown) == 0 {
		s.writeResult(msg.ID, nil)
		return
	}
	sections := make([]string, 0, len(shown)+1)
	for i := range shown {
		sections = append(sections, hoverSection(&shown[i]))
	}
	if left > 0 {
		sections = append(sections, "Findings here not shown: "+strconv.Itoa(left)+".")
	}
	s.writeResult(msg.ID, hoverResult{
		Contents: markupContent{Kind: markupMarkdown, Value: strings.Join(sections, paragraphBreak+"---"+paragraphBreak)},
		Range:    shown[0].diag.Range,
	})
}

// covers reports whether a position sits in a range. A whole-line range ends
// at the next line's start, which it does not cover.
func covers(r lspRange, p position) bool {
	if p.Line < r.Start.Line || (p.Line == r.Start.Line && p.Character < r.Start.Character) {
		return false
	}
	if p.Line < r.End.Line {
		return true
	}
	return p.Line == r.End.Line && p.Character <= r.End.Character && p.Line <= lastLine(r)
}

// lastLine is the last line a range covers.
func lastLine(r lspRange) int {
	if r.End.Character == 0 && r.End.Line > r.Start.Line {
		return r.End.Line - 1
	}
	return r.End.Line
}

// hoverSection renders one finding. Everything from the store is untrusted:
// prose is neutralized, the quote sits in a fence it cannot close, and every
// other value is a code span.
func hoverSection(shown *shownFinding) string {
	rec := shown.finding.Record
	head := []string{"**" + label(textOf(rec, "severity"), "untagged") + "**"}
	if rigor := textOf(rec, "rigor"); rigor != "" {
		head = append(head, "rigor "+span1(rigor))
	}
	head = append(head, span1(textOf(rec, "status")))
	parts := []string{strings.Join(head, messageSep)}
	if body := hoverProse(textOf(rec, "body")); body != "" {
		parts = append(parts, body)
	}
	quoteStatus := textOf(objectOf(rec, "verification"), "quote")
	if quote := textOf(rec, "quote"); quote != "" {
		title := "Evidence"
		if quoteStatus != "" {
			title += " (quote " + quoteWord(quoteStatus) + ")"
		}
		parts = append(parts, title+":", fenced(quote))
	}
	return strings.Join(append(parts, hoverFacts(shown)), paragraphBreak)
}

// hoverFacts is the finding's list: lens, rule, KB-IDs, proof, and identity.
func hoverFacts(shown *shownFinding) string {
	rec := shown.finding.Record
	var facts []string
	if lens := textOf(rec, "lens"); lens != "" {
		facts = append(facts, "- Lens: "+span1(lens))
	}
	if rule := ruleFact(rec); rule != "" {
		facts = append(facts, "- Rule: "+rule)
	}
	if len(shown.finding.Rules) > 0 {
		facts = append(facts, "- KB: "+kbFact(&shown.root, shown.finding.Rules))
	}
	facts = append(facts, "- Proof: "+proofFact(shown.finding.Check),
		"- Finding "+span1(shortSig(shown.diag.Data.Sig))+" in "+span1(shown.diag.Data.Bundle))
	return strings.Join(facts, newline)
}

// ruleFact names the tool and rule that raised a finding, "" for neither.
func ruleFact(rec *jq.Obj) string {
	var rule []string
	for _, key := range []string{"tool", "rule_id"} {
		if v := textOf(rec, key); v != "" {
			rule = append(rule, span1(v))
		}
	}
	return strings.Join(rule, " ")
}

// kbFact lists the KB-IDs, each linked to its row when the root has one.
func kbFact(root *servedRoot, rules []query.RuleRef) string {
	ids := make([]string, 0, len(rules))
	for _, ref := range rules {
		id := span1(ref.ID)
		if ref.Path != "" {
			id = "[" + id + "](" + root.uriFor(ref.Path) + "#L" + strconv.Itoa(ref.Line) + ")"
		}
		ids = append(ids, id)
	}
	return strings.Join(ids, ", ")
}

// proofFact is the check's verify status and command.
func proofFact(check *query.FindingCheck) string {
	switch {
	case check == nil:
		return "no check for this finding"
	case check.Status == "":
		return "not run" + messageSep + span1(check.Command)
	default:
		return span1(check.Status) + messageSep + span1(check.Command)
	}
}

// hoverProse renders a finding body, one neutralized paragraph per line.
func hoverProse(body string) string {
	var out []string
	for line := range strings.SplitSeq(untrusted.CapRunes(body, maxHoverBodyRunes), newline) {
		if p := untrusted.Paragraph(plainLine(line)); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, paragraphBreak)
}

// fenced renders a quote as a code block, indentation kept, tabs included.
func fenced(quote string) string {
	lines := strings.Split(untrusted.CapRunes(quote, maxHoverQuoteRunes), newline)
	for i := range lines {
		cells := strings.Split(lines[i], "\t")
		for j := range cells {
			cells[j] = visible(cells[j])
		}
		lines[i] = strings.Join(cells, "\t")
	}
	body := strings.TrimRight(strings.Join(lines, newline), newline)
	fence := untrusted.FenceFor(body, minFence)
	return fence + newline + body + newline + fence
}

// span1 renders one stored value as a capped, one-line code span.
func span1(v string) string {
	return untrusted.CodeSpan(untrusted.CapRunes(plainLine(v), maxHoverFieldRunes))
}

// quoteWord is a stored quote status for prose: one of the schema's words as
// is, anything else as a code span, so the store cannot inject Markdown.
func quoteWord(v string) string {
	switch v {
	case "unchecked", "verified", "unverified":
		return v
	}
	return span1(v)
}

// label is a stored word for bold text, or fallback when it is empty or not a
// plain word.
func label(v, fallback string) string {
	if severityFor(v) == severityHint {
		return fallback
	}
	return v
}

func textOf(o *jq.Obj, key string) string {
	if o == nil {
		return ""
	}
	v, _ := o.Get(key)
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func objectOf(o *jq.Obj, key string) *jq.Obj {
	v, _ := o.Get(key)
	if child, ok := v.(*jq.Obj); ok {
		return child
	}
	return nil
}
