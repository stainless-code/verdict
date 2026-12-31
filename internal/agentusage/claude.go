package agentusage

import (
	"encoding/json"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/spend"
)

const claudeResultType = "result"

func claudeResult(last []byte) (map[string]json.RawMessage, bool) {
	obj, ok := object(last)
	if !ok {
		return nil, false
	}
	if kind, ok := str(obj, "type"); !ok || kind != claudeResultType {
		return nil, false
	}
	return obj, true
}

func claudeCost(last []byte) (Measurement, bool) {
	obj, ok := claudeResult(last)
	if !ok {
		return Measurement{}, false
	}
	usd, ok := amount(obj, "total_cost_usd")
	if !ok {
		return Measurement{}, false
	}
	return Measurement{USD: spend.FormatRat(usd), PricedBy: spend.PricedMeasured}, true
}

// Denials lists the tool calls the agent CLI refused, as its structured stdout
// says: the tool, and the path it was for where there is one. Only claude says.
func Denials(t *Tap) []string {
	if t.format != agentcatalog.UsageClaudeJSON {
		return nil
	}
	_, last, _, ok := t.settled()
	if !ok {
		return nil
	}
	var result struct {
		Denials []struct {
			Tool  string `json:"tool_name"`
			Input struct {
				Path string `json:"file_path"`
			} `json:"tool_input"`
		} `json:"permission_denials"`
	}
	if _, ok := claudeResult(last); !ok || json.Unmarshal(last, &result) != nil {
		return nil
	}
	calls := make([]string, 0, len(result.Denials))
	for _, d := range result.Denials {
		calls = append(calls, strings.TrimSpace(d.Tool+" "+d.Input.Path))
	}
	return calls
}

// StoppedAtCost is true of an agent that ended itself at the cost limit it was
// started with. Only claude has one and says so.
func StoppedAtCost(t *Tap) bool {
	if t == nil || t.format != agentcatalog.UsageClaudeJSON {
		return false
	}
	_, last, _, ok := t.settled()
	if !ok {
		return false
	}
	obj, _ := claudeResult(last)
	subtype, _ := str(obj, "subtype")
	return subtype == "error_max_budget_usd"
}

// EndedInError is how an agent says that it broke off, whatever its exit status
// is: the kind of error, or "" for one that ended well or says nothing.
func EndedInError(t *Tap) string {
	if t == nil || t.format != agentcatalog.UsageClaudeJSON {
		return ""
	}
	_, last, _, ok := t.settled()
	if !ok {
		return ""
	}
	obj, ok := claudeResult(last)
	if !ok || string(obj["is_error"]) != "true" {
		return ""
	}
	if subtype, ok := str(obj, "subtype"); ok && subtype != "" && subtype != "success" {
		return subtype
	}
	return "an error"
}

func claudeText(last []byte) (string, bool) {
	obj, ok := claudeResult(last)
	if !ok {
		return "", false
	}
	return str(obj, "result")
}
