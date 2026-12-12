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

var piFailedStops = []string{"error", "aborted", "length"}

const piUnreadable = "its terminal record could not be read (too large, or cut short)"

const recordHeadBytes = 128

func piCost(kept [][]byte) (Measurement, bool) {
	total, billed, ok := piBilledTotal(kept)
	if !ok || !billed {
		return Measurement{}, false
	}
	return Measurement{USD: spend.FormatRat(total), PricedBy: spend.PricedMeasured}, true
}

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
		if usd.Sign() == 0 {
			return nil, false, false
		}
		billed = true
		total.Add(total, usd)
	}
	return total, billed, true
}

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

func (t *Tap) judgeRecord(line []byte) {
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

func headString(head []byte, key string) (string, bool) {
	_, rest, ok := bytes.Cut(head[:min(len(head), recordHeadBytes)], []byte(`"`+key+`":"`))
	if !ok {
		return "", false
	}
	value, _, ok := bytes.Cut(rest, []byte(`"`))
	return string(value), ok
}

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
