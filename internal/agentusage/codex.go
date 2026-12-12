package agentusage

import (
	"encoding/json"
	"math/big"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/spend"
)

const (
	codexTurnCompleted = "turn.completed"
	codexItemCompleted = "item.completed"
	codexAgentMessage  = "agent_message"
)

const tokensPerPrice = 1_000_000

// codexCost prices the last turn.completed event's usage from the operator's
// price table — verdict ships none. Codex fills that usage from the thread's
// running total, so the last one is the run's whole usage and summing turns
// would count earlier turns twice. The stream names no model, so only a model
// the launch named and the operator priced can be priced.
func codexCost(kept [][]byte, model string, prices agentcatalog.Prices) (Measurement, bool) {
	usage, ok := lastCodexUsage(objects(kept))
	if !ok || model == "" {
		return Measurement{}, false
	}
	price, ok := prices.For(model)
	if !ok {
		return Measurement{}, false
	}
	tokens, ok := codexTokens(usage)
	if !ok {
		return Measurement{}, false
	}
	// Cached input is a subset of input, and reasoning output a subset of
	// output, as the API bills them.
	usd := new(big.Rat)
	usd.Add(usd, perMillion(new(big.Rat).Sub(tokens.input, tokens.cached), price.InputUSD))
	usd.Add(usd, perMillion(tokens.cached, price.CachedInputUSD))
	usd.Add(usd, perMillion(tokens.output, price.OutputUSD))
	return Measurement{USD: spend.FormatRat(usd), PricedBy: spend.PricedTokens, Model: model}, true
}

type codexUsage struct{ input, cached, output *big.Rat }

func codexTokens(usage map[string]json.RawMessage) (codexUsage, bool) {
	input, okIn := count(usage, "input_tokens")
	cached, okCached := count(usage, "cached_input_tokens")
	output, okOut := count(usage, "output_tokens")
	if !okIn || !okCached || !okOut || cached.Cmp(input) > 0 {
		return codexUsage{}, false
	}
	if writes, ok := count(usage, "cache_write_input_tokens"); ok && writes.Sign() > 0 {
		return codexUsage{}, false
	}
	if input.Sign() == 0 && output.Sign() == 0 {
		return codexUsage{}, false
	}
	return codexUsage{input: input, cached: cached, output: output}, true
}

func perMillion(tokens *big.Rat, priceUSD string) *big.Rat {
	rate, ok := new(big.Rat).SetString(priceUSD)
	if !ok {
		return new(big.Rat)
	}
	cost := new(big.Rat).Mul(tokens, rate)
	return cost.Quo(cost, big.NewRat(tokensPerPrice, 1))
}

func lastCodexUsage(objs []map[string]json.RawMessage) (map[string]json.RawMessage, bool) {
	for _, obj := range slices.Backward(objs) {
		if kind, ok := str(obj, "type"); ok && kind == codexTurnCompleted {
			return child(obj, "usage")
		}
	}
	return nil, false
}

func codexText(kept [][]byte) (string, bool) {
	var texts []string
	for _, obj := range objects(kept) {
		if text, ok := agentMessage(obj); ok {
			texts = append(texts, text)
		}
	}
	if len(texts) == 0 {
		return "", false
	}
	return strings.Join(texts, "\n"), true
}

func agentMessage(obj map[string]json.RawMessage) (string, bool) {
	if kind, ok := str(obj, "type"); !ok || kind != codexItemCompleted {
		return "", false
	}
	item, ok := child(obj, "item")
	if !ok {
		return "", false
	}
	if kind, ok := str(item, "type"); !ok || kind != codexAgentMessage {
		return "", false
	}
	return str(item, "text")
}
