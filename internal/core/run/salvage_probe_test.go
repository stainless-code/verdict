package run

import (
	"testing"
)

const (
	jsonFence  = "```json"
	fenceClose = "```"
	inlineTick = "````"
)

func TestLastFindingsBlockFenceShapes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		stdout string
		want   string
	}{
		{
			name: "nested fences",
			stdout: "\n" +
				jsonFence + "\n" +
				`{ "schema_version": "1", "findings": [{"path": "p", "line": 1, "claim": "c", "quote": "q", "severity": "critical", "confidence": "high"}] }` + "\n" +
				fenceClose + "\n" +
				fenceClose + "\n" +
				jsonFence + "\n" +
				`{ "schema_version": "1", "findings": [] }` + "\n" +
				fenceClose + "\n",
			want: `{ "schema_version": "1", "findings": [] }`,
		},
		{
			name:   "CRLF",
			stdout: jsonFence + "\r\n" + `{ "schema_version": "1", "findings": [] }` + "\r\n" + fenceClose,
			want:   `{ "schema_version": "1", "findings": [] }`,
		},
		{
			name: "json fence inside quoted block",
			stdout: "\nSome text\n" +
				inlineTick + " " + jsonFence + " " + inlineTick + "\n" +
				"{...}\n" +
				inlineTick + " " + fenceClose + " " + inlineTick + "\n" +
				jsonFence + "\n" +
				`{ "schema_version": "1", "findings": [{"path": "p", "line": 1, "claim": "c", "quote": "q", "severity": "critical", "confidence": "high"}] }` + "\n" +
				fenceClose + "\n" +
				"A quoted opening and a plain close: " + inlineTick + " " + jsonFence + " " + inlineTick + "\n" +
				`{ "schema_version": "1", "findings": [] }` + "\n" +
				fenceClose + "\n",
			want: `{ "schema_version": "1", "findings": [{"path": "p", "line": 1, "claim": "c", "quote": "q", "severity": "critical", "confidence": "high"}] }`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assertFindingsBlock(t, tt.stdout, tt.want)
		})
	}
}
