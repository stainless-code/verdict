package mcp

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

const tierStore = `[{"kind":"inline","path":"notes.txt","side":"RIGHT","line":2,` +
	`"anchored":true,"body":"Usable body here with enough substance.","suggestion":null,` +
	`"inBounds":true,"rigor":"walked","severity":"informational",` +
	`"sig":"1111111111111111111111111111111111111111","sig_version":"1",` +
	`"firstSeen":"aaaaaaa","lastSeen":"aaaaaaa","status":"open","rationale":"","history":[]}]`

func TestReportToolRefusesRemovedGateFlags(t *testing.T) {
	fixture(t)
	writeFile(t, ".verdict/state/5101/findings.json", tierStore)
	for _, flag := range []string{"check", "maxRisk", "completeness", "live"} {
		t.Run(flag, func(t *testing.T) {
			cfg := testConfig()
			frames := serve(t, &cfg, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"report",`+
				`"arguments":{"repo":"acme/app","pr":"5101","flags":{"`+flag+`":"critical"}}}}`)
			f := frames["1"]
			if f.Error == nil || !strings.Contains(f.Error.Message, `unknown argument "flags.`+flag+`"`) {
				t.Fatalf("report flags.%s was not refused as unknown: %+v / %s", flag, f.Error, f.Result)
			}
		})
	}
}

func TestReadyToolRefusesTheCheckGate(t *testing.T) {
	fixture(t)
	cfg := testConfig()
	cfg.Commanders = map[string]core.Commander{"ready": spawnlessCommander{}}
	frames := serve(t, &cfg, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ready",`+
		`"arguments":{"repo":"acme/app","pr":"5101","check":true}}}`)
	f := frames["1"]
	if f.Error == nil || !strings.Contains(f.Error.Message, `unknown argument "check"`) {
		t.Fatalf("ready check was not refused as unknown: %+v / %s", f.Error, f.Result)
	}
}
