package mcp

import (
	"encoding/json"
	"testing"

	postcore "github.com/stainless-code/verdict/internal/core/post"
)

func TestDecodePostCarriesTheSecretOverride(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args string
		want bool
	}{
		{name: "override set", args: `{"flags":{"allowSecretValues":true}}`, want: true},
		{name: "override absent", args: `{"flags":{}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := decodePostOverride(t, tc.args); got != tc.want {
				t.Errorf("decodePost(%s).AllowSecretValues = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func decodePostOverride(t *testing.T, args string) bool {
	t.Helper()
	a, err := newArgs(json.RawMessage(args))
	if err != nil {
		t.Fatalf("newArgs(%s): %v", args, err)
	}
	var req postcore.Request
	decodePost(&req, a)
	if err := a.done(); err != nil {
		t.Fatalf("decodePost(%s): %v", args, err)
	}
	return req.Flags.AllowSecretValues
}
