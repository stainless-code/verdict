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
	key := s.uriKeys[uri]
	diags := s.fileDiagnostics(key, uri, s.docs[key])
	roots := s.rootsSnapshot()
	layer := s.layer
	s.stateMu.Unlock()
	var out []shownFinding
	left := 0
	for i := range diags {
		switch {
		case ctx.Err() != nil:
			return nil, 0
		case diags[i].Data.Sig == "": // a pack diagnostic names no finding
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
	view := hoverView{plain: s.clientReads().plainHover}
	sections := make([]string, 0, len(shown)+1)
	for i := range shown {
		sections = append(sections, view.section(&shown[i]))
	}
	if left > 0 {
		sections = append(sections, "Findings here not shown: "+strconv.Itoa(left)+".")
	}
	s.writeResult(msg.ID, hoverResult{
		Contents: markupContent{Kind: view.kind(), Value: strings.Join(sections, paragraphBreak+"---"+paragraphBreak)},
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

// hoverView renders findings in the markup the client reads. Both shapes cap
// each value alike and drop control and bidi runes. Everything from the store
// is untrusted: in Markdown, prose is neutralized, the quote sits in a fence
// it cannot close, and every other value is a code span; in plain text, the
// body and quote are indented, so neither can pass for one of verdict's lines.
type hoverView struct{ plain bool }

const plainIndent = "  "

func (v hoverView) kind() string {
	if v.plain {
		return markupPlaintext
	}
	return markupMarkdown
}

// section renders one finding.
func (v hoverView) section(shown *shownFinding) string {
	rec := shown.finding.Record
	severity := label(textOf(rec, "severity"), "untagged")
	if !v.plain {
		severity = "**" + severity + "**"
	}
	head := []string{severity}
	if rigor := textOf(rec, "rigor"); rigor != "" {
		head = append(head, "rigor "+v.value(rigor))
	}
	head = append(head, v.value(textOf(rec, "status")))
	parts := []string{strings.Join(head, messageSep)}
	if body := v.prose(textOf(rec, "body")); body != "" {
		parts = append(parts, body)
	}
	quoteStatus := textOf(objectOf(rec, "verification"), "quote")
	if quote := textOf(rec, "quote"); quote != "" {
		title := "Evidence"
		if quoteStatus != "" {
			title += " (quote " + v.quoteWord(quoteStatus) + ")"
		}
		parts = append(parts, title+":", v.quote(quote))
	}
	return strings.Join(append(parts, v.facts(shown)), paragraphBreak)
}

// facts is the finding's list: lens, rule, KB-IDs, proof, and identity.
func (v hoverView) facts(shown *shownFinding) string {
	rec := shown.finding.Record
	var facts []string
	if lens := textOf(rec, "lens"); lens != "" {
		facts = append(facts, "- Lens: "+v.value(lens))
	}
	if rule := v.rule(rec); rule != "" {
		facts = append(facts, "- Rule: "+rule)
	}
	if len(shown.finding.Rules) > 0 {
		facts = append(facts, "- KB: "+v.kb(&shown.root, shown.finding.Rules))
	}
	facts = append(facts, "- Proof: "+v.proof(shown.finding.Check),
		"- Finding "+v.value(shortSig(shown.diag.Data.Sig))+" in "+v.value(shown.diag.Data.Bundle))
	return strings.Join(facts, newline)
}

// rule names the tool and rule that raised a finding, "" for neither.
func (v hoverView) rule(rec *jq.Obj) string {
	var rule []string
	for _, key := range []string{"tool", "rule_id"} {
		if found := textOf(rec, key); found != "" {
			rule = append(rule, v.value(found))
		}
	}
	return strings.Join(rule, " ")
}

// kb lists the KB-IDs, each with its row when the root has one.
func (v hoverView) kb(root *servedRoot, rules []query.RuleRef) string {
	ids := make([]string, 0, len(rules))
	for _, ref := range rules {
		id := v.value(ref.ID)
		if ref.Path != "" {
			row := root.uriFor(ref.Path) + "#L" + strconv.Itoa(ref.Line)
			if v.plain {
				id += " (" + row + ")"
			} else {
				id = "[" + id + "](" + row + ")"
			}
		}
		ids = append(ids, id)
	}
	return strings.Join(ids, ", ")
}

// proof is the check's verify status and command.
func (v hoverView) proof(check *query.FindingCheck) string {
	switch {
	case check == nil:
		return "no check for this finding"
	case check.Status == "":
		return "not run" + messageSep + v.value(check.Command)
	default:
		return v.value(check.Status) + messageSep + v.value(check.Command)
	}
}

// prose renders a finding body, one paragraph or indented line per line.
func (v hoverView) prose(body string) string {
	var out []string
	for line := range strings.SplitSeq(untrusted.CapRunes(body, maxHoverBodyRunes), newline) {
		text := plainLine(line)
		switch {
		case text == "":
		case v.plain:
			out = append(out, plainIndent+text)
		default:
			out = append(out, untrusted.Paragraph(text))
		}
	}
	if v.plain {
		return strings.Join(out, newline)
	}
	return strings.Join(out, paragraphBreak)
}

// quote renders the evidence quote, indentation kept, tabs included.
func (v hoverView) quote(quote string) string {
	lines := strings.Split(untrusted.CapRunes(quote, maxHoverQuoteRunes), newline)
	for i := range lines {
		cells := strings.Split(lines[i], "\t")
		for j := range cells {
			cells[j] = visible(cells[j])
		}
		lines[i] = strings.Join(cells, "\t")
	}
	body := strings.TrimRight(strings.Join(lines, newline), newline)
	if v.plain {
		return plainIndent + strings.ReplaceAll(body, newline, newline+plainIndent)
	}
	fence := untrusted.FenceFor(body, minFence)
	return fence + newline + body + newline + fence
}

// value renders one stored value on one line, capped, as a code span in
// Markdown.
func (v hoverView) value(stored string) string {
	text := untrusted.CapRunes(plainLine(stored), maxHoverFieldRunes)
	if v.plain {
		return text
	}
	return untrusted.CodeSpan(text)
}

// quoteWord is a stored quote status for prose: one of the schema's words as
// is, anything else as a value, so the store cannot inject Markdown.
func (v hoverView) quoteWord(status string) string {
	switch status {
	case "unchecked", "verified", "unverified":
		return status
	}
	return v.value(status)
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
