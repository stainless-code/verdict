package agentusage

import (
	"bytes"
	"encoding/json"
	"math/big"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/spend"
)

// piMessageEnd is the pi session event carrying one finished message: its
// usage (cost included) and, for an assistant message, its text.
const (
	piMessageEnd    = "message_end"
	piCompactionEnd = "compaction_end"
	piAgentSettled  = "agent_settled"
	piRoleAssistant = "assistant"
	piTextKind      = "text"
	piFieldType     = "type"
	piFieldMessage  = "message"
	piFieldContent  = "content"
	piFieldRole     = "role"
	piFieldStop     = "stopReason"
	piFieldError    = "errorMessage"
)

// piFailedStops are the terminal stop reasons that say pi's own run failed or
// was cut short: the response never completed, so a review it printed is not
// its verdict. Pi's JSON mode reports these in the stream instead of a
// nonzero exit status.
var piFailedStops = []string{"error", "aborted", "length"}

// piUnreadable is the verdict for a terminal record that could not be read:
// unknown is never taken for a clean stop.
const piUnreadable = "its terminal record could not be read (too large, or cut short)"

// recordHeadBytes is how much of an unreadable record is searched for its type
// and role; pi writes both before any content.
const recordHeadBytes = 128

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

// piBilledTotal sums every billed message's reported cost. Any call whose
// usage does not read, or reads zero, leaves the stream unmeasurable rather
// than partly summed.
func piBilledTotal(kept [][]byte) (total *big.Rat, billed, ok bool) {
	total = new(big.Rat)
	for _, obj := range objects(kept) {
		usd, isBilled, readable := piBilledAmount(obj)
		if !readable {
			return nil, false, false
		}
		if !isBilled {
			continue
		}
		// A provider that bills without publishing rates reports zero. One run
		// can route calls to models with rates and without, so a single zero
		// leaves the total unknown rather than short.
		if usd.Sign() == 0 {
			return nil, false, false
		}
		billed = true
		total.Add(total, usd)
	}
	return total, billed, true
}

// piBilledAmount reads one record's billed amount: a finished message, or the
// summarization call pi bills separately when it compacts the conversation.
func piBilledAmount(obj map[string]json.RawMessage) (usd *big.Rat, billed, ok bool) {
	kind, hasKind := str(obj, piFieldType)
	switch {
	case !hasKind:
		return nil, false, true
	case kind == piCompactionEnd:
		return piCompactionCost(obj)
	case kind == piMessageEnd:
		return piMessageCost(obj)
	}
	return nil, false, true
}

// piCompactionCost reads one compaction_end record's summarization spend: a
// failed or aborted compaction bills nothing here and reads unmeasurable, so
// the run it belonged to stays unpriced rather than undercounted.
func piCompactionCost(obj map[string]json.RawMessage) (*big.Rat, bool, bool) {
	result, ok := child(obj, "result")
	if !ok {
		return nil, false, false
	}
	usage, ok := child(result, "usage")
	if !ok {
		return nil, false, false
	}
	cost, ok := child(usage, "cost")
	if !ok {
		return nil, false, false
	}
	usd, ok := amount(cost, "total")
	return usd, true, ok
}

// piMessageCost reads one finished message's reported cost: the usage block's
// cost total, a nonnegative JSON number. billed is false for a message pi did
// not bill — a user turn — while an assistant message without a cost, or with
// one that does not read, is unmeasurable rather than free.
func piMessageCost(obj map[string]json.RawMessage) (usd *big.Rat, billed, ok bool) {
	message, hasMessage := child(obj, piFieldMessage)
	if !hasMessage {
		return nil, false, false
	}
	usage, hasUsage := child(message, "usage")
	if !hasUsage {
		role, _ := str(message, piFieldRole)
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
	message, ok := child(obj, piFieldMessage)
	if !ok {
		return "", false
	}
	if role, ok := str(message, piFieldRole); !ok || role != piRoleAssistant {
		return "", false
	}
	raw, ok := message[piFieldContent]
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
	if kind, ok := str(obj, piFieldType); !ok || kind != piTextKind {
		return "", false
	}
	return str(obj, "text")
}

// Failure reports a pi stream whose own run failed or was cut short: the
// reason to print, pi's own error text behind it, and whether it failed. Pi's
// JSON mode prints these instead of setting a failure exit status, so a caller
// that only reads the wait code would treat the run as clean. Other formats,
// and a nil tap, read false: their wait code already says it.
func Failure(t *Tap) (reason, detail string, failed bool) {
	if t == nil {
		return "", "", false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.flush()
	return t.failure, t.detail, t.failure != ""
}

// judge updates a pi stream's verdict from one line, the last record to state
// one winning: a retried response that completes clears the failure before it.
// whole is false for a line cut short or dropped for its size, of which only
// the head is given.
func (t *Tap) judge(line []byte, whole bool) {
	if t.format != agentcatalog.UsagePiJSON {
		return
	}
	if whole {
		t.judgeRecord(line)
		return
	}
	if piTerminalHead(line) {
		t.failure, t.detail = piUnreadable, ""
	}
}

// judgeRecord is judge for a record that decodes.
func (t *Tap) judgeRecord(line []byte) {
	// Most lines are streaming deltas; do not decode them.
	if !bytes.Contains(line, []byte(piMessageEnd)) && !bytes.Contains(line, []byte(piAgentSettled)) {
		return
	}
	obj, ok := object(line)
	if !ok {
		return
	}
	if aborted, ok := piSettledAborted(obj); ok && aborted {
		t.failure, t.detail = "pi settled the run aborted", ""
		return
	}
	if stop, ok := piAssistantStop(obj); ok {
		t.failure, t.detail = piStopReason(obj, stop)
	}
}

// piTerminalHead reports whether a record that cannot be read whole could have
// stated the verdict: an object not shown to be some other kind of record, or
// a finished message not shown to be some other role's. Pi's records are
// objects, so a long plain-text line is none of them.
func piTerminalHead(head []byte) bool {
	if !bytes.HasPrefix(bytes.TrimSpace(head), []byte("{")) {
		return false
	}
	kind, named := headString(head, piFieldType)
	if !named || kind == piAgentSettled {
		return true
	}
	if kind != piMessageEnd {
		return false
	}
	role, ok := headString(head, piFieldRole)
	return !ok || role == piRoleAssistant
}

// headString reads the string value at key's first occurrence in the leading
// bytes of a record too broken or too long to decode.
func headString(head []byte, key string) (string, bool) {
	_, rest, ok := bytes.Cut(head[:min(len(head), recordHeadBytes)], []byte(`"`+key+`":"`))
	if !ok {
		return "", false
	}
	value, _, ok := bytes.Cut(rest, []byte(`"`))
	return string(value), ok
}

// piSettledAborted reads one agent_settled record's aborted flag.
func piSettledAborted(obj map[string]json.RawMessage) (bool, bool) {
	if kind, ok := str(obj, piFieldType); !ok || kind != piAgentSettled {
		return false, false
	}
	raw, ok := obj["aborted"]
	if !ok {
		return false, false
	}
	var aborted bool
	if json.Unmarshal(raw, &aborted) != nil {
		return false, true
	}
	return aborted, true
}

// piAssistantStop reads one finished assistant message's stop reason.
func piAssistantStop(obj map[string]json.RawMessage) (string, bool) {
	if kind, ok := str(obj, piFieldType); !ok || kind != piMessageEnd {
		return "", false
	}
	message, ok := child(obj, piFieldMessage)
	if !ok {
		return "", false
	}
	if role, ok := str(message, piFieldRole); !ok || role != piRoleAssistant {
		return "", false
	}
	return str(message, piFieldStop)
}

// piStopReason judges one terminal stop reason: the reason to print for a
// failed one, with the error pi attached to it, and "" for a completed
// response.
func piStopReason(obj map[string]json.RawMessage, stop string) (reason, detail string) {
	if !slices.Contains(piFailedStops, stop) {
		return "", ""
	}
	reason = `stop reason "` + stop + `"`
	if message, ok := child(obj, piFieldMessage); ok {
		if text, ok := str(message, piFieldError); ok && text != "" {
			return reason + ": " + text, text
		}
	}
	return reason, ""
}
