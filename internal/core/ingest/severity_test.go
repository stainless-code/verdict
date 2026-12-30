package ingestcore

import (
	"fmt"
	"strings"
	"testing"
)

// A decision covers the severity it was made for, and anything lower.
func TestAToolThatRaisesTheSeverityOpensItsFindingAgain(t *testing.T) {
	const payload = `{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"semgrep"}},"results":[
		{"ruleId":"r.one","level":"LEVEL","message":{"text":"The token is not checked"},"partialFingerprints":{"id":"fp"},
		"locations":[{"physicalLocation":{"artifactLocation":{"uri":"pkg/auth.go"},"region":{"startLine":12}}}]}]}]}`
	at := func(level string) string { return strings.Replace(payload, "LEVEL", level, 1) }
	for _, tc := range []struct{ decided, then, want string }{
		{decided: "note", then: "error", want: "open critical reopened"},
		{decided: "error", then: "note", want: "false-positive critical reported"},
		{decided: "error", then: "error", want: "false-positive critical reported"},
	} {
		t.Run(tc.decided+" then "+tc.then, func(t *testing.T) {
			repoRoot, dir := setupBundle(t, "64", "abc1234")
			mustRunIngest(t, repoRoot, "64", at(tc.decided))
			markFirstFalsePositive(t, dir)
			mustRunIngest(t, repoRoot, "64", at(tc.then))
			entry := loadStoreEntries(t, dir)[0]
			if got := fmt.Sprint(entry["status"], " ", entry["severity"], " ", lastEvent(entry)); got != tc.want {
				t.Errorf("%s, want %s", got, tc.want)
			}
		})
	}
}

func lastEvent(entry map[string]any) any {
	history, ok := entry["history"].([]any)
	if !ok || len(history) == 0 {
		return nil
	}
	if event, ok := history[len(history)-1].(map[string]any); ok {
		return event["event"]
	}
	return nil
}
