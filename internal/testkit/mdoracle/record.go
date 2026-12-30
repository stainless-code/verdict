package mdoracle

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

const (
	keyLine   = "line"
	keyPath   = "path"
	keyQuote  = "quote"
	keyStatus = "status"
	atLine    = 3
)

// Record is a stored finding with value in every text field a renderer reads.
// The fields that select what is rendered keep real values. Pairs of key and
// value replace top-level fields.
func Record(t *testing.T, value string, pairs ...any) *jq.Obj {
	t.Helper()
	fields := map[string]any{
		"kind": "inline", "side": "RIGHT", keyLine: atLine, "start_line": 1,
		"anchored": true, "inBounds": true, keyStatus: "open",
		"severity": "important", "rigor": "walked", "confidence": "contested",
		"finder_confidence": "high",
	}
	for _, key := range []string{
		"sig", "sig_version", keyPath, "heading", "body", "claim", "suggestion",
		"lens", "rigor_source", "category", keyQuote, "firstSeen", "lastSeen",
		"rationale", "triagedAt", "triagedBy", "source", "tool", "rule_id",
		"fingerprint", "dropReason",
	} {
		fields[key] = value
	}
	fields["sources"] = []any{value}
	fields["kb"] = []any{value}
	fields["brief"] = map[string]any{
		"sites":   []any{map[string]any{keyPath: value, keyLine: atLine}},
		"outcome": value, "approach": value, "questions": []any{value},
	}
	fields["withheld"] = nil
	fields["place"] = map[string]any{
		"file": value, "lines": value, "above": value, "below": value, "up": 1, "down": 1,
		"before": value, "after": value, "rest": 1, keyLine: atLine, "span": 1, "alone": true, "whole": true,
	}
	fields["reviewed"] = map[string]any{"state": value, "file": value, "lines": true}
	fields["reported_as"] = value
	fields["proposal"] = map[string]any{keyStatus: value, "rationale": value, "at": value}
	fields["reproduction"] = map[string]any{keyStatus: value, "command": value, "output": value}
	fields["history"] = []any{map[string]any{"at": value, "event": value, "by": value}}
	fields["verification"] = map[string]any{
		keyQuote: "verified",
		"panel":  []any{map[string]any{"model": value, "verdict": value, "reason": value}},
		"cross": map[string]any{
			"execution_id": value, keyStatus: "contested",
			"origins": []any{value}, "expected": []any{value},
			"checks": []any{map[string]any{
				"checker": value, "verdict": "refuted", "quote_status": "verified", "evidence": value,
				keyQuote: map[string]any{keyPath: value, "side": "RIGHT", keyLine: atLine, "text": value},
			}},
		},
	}
	for i := 0; i+1 < len(pairs); i += 2 {
		key, ok := pairs[i].(string)
		if !ok {
			t.Fatalf("pair %d has no key", i)
		}
		fields[key] = pairs[i+1]
	}
	raw, err := jq.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := jq.DecodeOrdered(raw)
	if err != nil {
		t.Fatal(err)
	}
	record, ok := decoded.(*jq.Obj)
	if !ok {
		t.Fatalf("record decoded as %T", decoded)
	}
	return record
}

// Check fails the test when a renderer left value live, or never wrote it.
func Check(t *testing.T, surface, value, out string) {
	t.Helper()
	if bad := Live(out); bad != "" {
		t.Errorf("%s leaves %q live\ninput %q\noutput:\n%s", surface, bad, value, out)
	}
}

// Reached fails the test when no rendering carried the marker, so the sweep
// stopped exercising the surface.
func Reached(t *testing.T, surface string, outputs ...string) {
	t.Helper()
	for _, out := range outputs {
		if strings.Contains(out, Marker) {
			return
		}
	}
	t.Errorf("%s never wrote the stored text, so nothing was checked:\n%v", surface, outputs)
}
