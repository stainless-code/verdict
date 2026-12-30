// Package reviewdoc maps the findings-only review document to the internal
// merge shape and renders the deterministic review body.
package reviewdoc

import (
	"encoding/json"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
)

// Prepare rewrites one checked review document into the internal merge shape.
func Prepare(review *jq.Obj) {
	for _, item := range Findings(review) {
		if m, ok := item.(*jq.Obj); ok {
			prepareFinding(m)
		}
	}
}

func prepareFinding(m *jq.Obj) {
	if claim, has := m.Get("claim"); has {
		m.Set("body", claim)
	}
	if confidence, has := m.Get("confidence"); has {
		m.Set("finder_confidence", confidence)
	}
}

// Summary returns the optional human summary.
func Summary(review *jq.Obj) string {
	if review == nil {
		return ""
	}
	value, _ := review.Get("summary")
	if value == nil {
		return ""
	}
	return jq.R(value)
}

// Findings returns the raw findings array.
func Findings(review *jq.Obj) []any {
	return rawArray(review, "findings")
}

// SpecChecks returns the raw spec-check array.
func SpecChecks(review *jq.Obj) []any {
	return rawArray(review, "spec_checks")
}

// Receipts returns the raw receipt array.
func Receipts(review *jq.Obj) []any {
	return rawArray(review, "receipts")
}

func rawArray(review *jq.Obj, key string) []any {
	if review == nil {
		return nil
	}
	value, _ := review.Get(key)
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	return items
}

// SpecChecksTyped decodes the raw spec checks into the stored shape.
func SpecChecksTyped(review *jq.Obj) []core.SpecCheck {
	return decodeSlice[core.SpecCheck](SpecChecks(review))
}

// ReceiptsTyped decodes the raw receipts into the stored shape.
func ReceiptsTyped(review *jq.Obj) []core.Receipt {
	return decodeSlice[core.Receipt](Receipts(review))
}

func decodeSlice[T any](items []any) []T {
	out := make([]T, 0, len(items))
	for _, item := range items {
		if value, ok := decodeOne[T](item); ok {
			out = append(out, value)
		}
	}
	return out
}

func decodeOne[T any](item any) (T, bool) {
	var value T
	raw, ok := rawJSON(item)
	if !ok {
		return value, false
	}
	return value, json.Unmarshal(raw, &value) == nil
}

func rawJSON(item any) ([]byte, bool) {
	if obj, ok := item.(*jq.Obj); ok {
		return []byte(obj.MarshalCompact()), true
	}
	raw, err := json.Marshal(item)
	return raw, err == nil
}

// SpecFailuresOfBundle reads the record receipt's stored spec checks and
// returns every check that withholds approval, in stored order.
func SpecFailuresOfBundle(dir string) []core.SpecFailure {
	return SpecFailures(recordOf(dir))
}

// SpecChecksOfBundle reads every spec check the record receipt stores.
func SpecChecksOfBundle(dir string) []core.SpecCheck {
	return SpecChecksTyped(recordOf(dir))
}

func recordOf(dir string) *jq.Obj {
	raw, err := noblock.ReadFile(dir + readcommonRecordSuffix)
	if err != nil {
		return nil
	}
	doc, err := jq.DecodeOrdered(raw)
	if err != nil {
		return nil
	}
	obj, ok := doc.(*jq.Obj)
	if !ok {
		return nil
	}
	return obj
}

const readcommonRecordSuffix = "/record.json"

// HasSpecFailure reports a spec check that withholds approval in a review or
// record: one the code violates, or one nothing implements.
func HasSpecFailure(obj *jq.Obj) bool {
	return len(SpecFailures(obj)) > 0
}

// SpecFailures returns the status and item of every spec check that withholds
// approval, `violated` and `unmet`, in stored order.
func SpecFailures(obj *jq.Obj) []core.SpecFailure {
	var out []core.SpecFailure
	for _, item := range SpecChecks(obj) {
		m, ok := item.(*jq.Obj)
		if !ok {
			continue
		}
		status, _ := m.Get("status")
		name := jq.R(status)
		if name != statusViolated && name != statusUnmet {
			continue
		}
		text, _ := m.Get("item")
		out = append(out, core.SpecFailure{Status: name, Item: jq.R(text)})
	}
	return out
}

// Verdict lead lines written at the top of every rendered review body.
const (
	CleanLead                = "> ✅ No new issues found.\n"
	MinorLead                = "> ℹ️ Informational findings only.\n"
	AttentionLead            = "> ⚠️ Findings require attention.\n"
	EvidenceInsufficientLead = "> ⛔ Evidence checks insufficient — no approval.\n"
)
