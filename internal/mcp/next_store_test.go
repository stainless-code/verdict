package mcp

import "testing"

func TestNextToolRefusesUnreadableStore(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, ".verdict/state/5101/findings.json", "[42]")
	cfg := testConfig()
	frames := serve(t, &cfg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"next",`+
			`"arguments":{"repo":"acme/app","pr":"5101"}}}`)
	refusal := toolRefusal(t, frames["1"])
	if refusal.Code != "corrupt-store" {
		t.Fatalf("next refusal = %s: %q; want corrupt-store", refusal.Code, refusal.Message)
	}
}
