package agentusage

import (
	"encoding/json"
	"math/big"
	"strings"

	"github.com/stainless-code/verdict/internal/spend"
)

// piMessageEnd is the pi session event carrying one finished message: its
// usage (cost included) and, for an assistant message, its text.
const (
	piMessageEnd    = "message_end"
	piRoleAssistant = "assistant"
	piTextKind      = "text"
)

// piCost sums the cost pi reports for every finished message. Pi bills one
// model call per message and reports that call's own cost, so the sum is the
// run's spend — never a running total to dedupe.
func piCost(kept [][]byte) (Measurement, bool) {
	total, billed, ok := piBilledTotal(kept)
	if !ok || !billed {
		return Measurement{}, false
	}
	return Measurement{USD: spend.FormatRat(total), PricedBy: spend.PricedMeasured}, true
}

// piBilledTotal sums every billed message's reported cost. Any message whose
// usage does not read leaves the stream unmeasurable rather than partly
// summed.
func piBilledTotal(kept [][]byte) (total *big.Rat, billed, ok bool) {
	total = new(big.Rat)
	for _, obj := range objects(kept) {
		usd, isBilled, readable := piMessageCost(obj)
		if !readable {
			return nil, false, false
		}
		if !isBilled {
			continue
		}
		billed = true
		total.Add(total, usd)
	}
	return total, billed, true
}

// piMessageCost reads one finished message's reported cost: the usage block's
// cost total, a nonnegative JSON number. billed is false for a message pi did
// not bill — a user turn — while an assistant message without a cost, or with
// one that does not read, is unmeasurable rather than free.
func piMessageCost(obj map[string]json.RawMessage) (usd *big.Rat, billed, ok bool) {
	if kind, hasKind := str(obj, "type"); !hasKind || kind != piMessageEnd {
		return nil, false, true
	}
	message, hasMessage := child(obj, "message")
	if !hasMessage {
		return nil, false, false
	}
	usage, hasUsage := child(message, "usage")
	if !hasUsage {
		role, _ := str(message, "role")
		return nil, false, role != piRoleAssistant
	}
	cost, hasCost := child(usage, "cost")
	if !hasCost {
		return nil, false, false
	}
	usd, ok = amount(cost, "total")
	return usd, true, ok
}

// piText joins every assistant message's text blocks in order, so a review
// printed in an earlier message than the last is still found.
func piText(kept [][]byte) (string, bool) {
	var texts []string
	for _, obj := range objects(kept) {
		if text, ok := piAssistantText(obj); ok && text != "" {
			texts = append(texts, text)
		}
	}
	if len(texts) == 0 {
		return "", false
	}
	return strings.Join(texts, "\n"), true
}

// piAssistantText reads one message_end record's assistant text: the string
// form of a plain message, or every text block of a structured one. A
// non-assistant message carries no text a review wrote.
func piAssistantText(obj map[string]json.RawMessage) (string, bool) {
	message, ok := child(obj, "message")
	if !ok {
		return "", false
	}
	if role, ok := str(message, "role"); !ok || role != piRoleAssistant {
		return "", false
	}
	raw, ok := message["content"]
	if !ok {
		return "", false
	}
	return piContent(raw)
}

// piContent reads one assistant message's content: a plain string, or a
// block list whose text blocks join in order.
func piContent(raw json.RawMessage) (string, bool) {
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		return plain, true
	}
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return "", false
	}
	out := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if text, ok := piTextContent(block); ok {
			out = append(out, text)
		}
	}
	return strings.Join(out, "\n"), true
}

// piTextContent reads one content block's text when it is a text block.
func piTextContent(raw json.RawMessage) (string, bool) {
	obj, ok := object(raw)
	if !ok {
		return "", false
	}
	if kind, ok := str(obj, "type"); !ok || kind != piTextKind {
		return "", false
	}
	return str(obj, "text")
}
