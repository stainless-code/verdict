package agentusage

import (
	"encoding/json"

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

func claudeText(last []byte) (string, bool) {
	obj, ok := claudeResult(last)
	if !ok {
		return "", false
	}
	return str(obj, "result")
}
