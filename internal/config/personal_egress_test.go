package config

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestPersonalEgressHosts: both keys read back as the host:port the review
// proxy matches.
func TestPersonalEgressHosts(t *testing.T) {
	got, ref := ParsePersonal([]byte(`{"sandbox":{"egress_hosts":["Gateway.corp.test","llm.corp.test:8443"]},` +
		`"agents":{"mine":{"binary":"mine","egress_hosts":["api.provider.test"]}}}`))
	if ref != nil {
		t.Fatalf("ParsePersonal: %v", ref)
	}
	if want := []string{"gateway.corp.test:443", "llm.corp.test:8443"}; !slices.Equal(got.Sandbox.EgressHosts, want) {
		t.Errorf("sandbox egress hosts = %q, want %q", got.Sandbox.EgressHosts, want)
	}
	if want := []string{"api.provider.test:443"}; len(got.Agents) != 1 || !slices.Equal(got.Agents[0].EgressHosts, want) {
		t.Errorf("agents = %+v, want egress hosts %q", got.Agents, want)
	}
}

// TestPersonalEgressHostRefusals: a value that does not name one destination
// refuses rather than widening the way out.
func TestPersonalEgressHostRefusals(t *testing.T) {
	many := make([]string, 0, 65)
	for i := range 65 {
		many = append(many, `"h`+strconv.Itoa(i)+`.test"`)
	}
	over := "[" + strings.Join(many, ",") + "]"
	for _, key := range []struct{ prefix, path, suffix string }{
		{prefix: `{"sandbox":{"egress_hosts":`, path: "$.sandbox.egress_hosts", suffix: `}}`},
		{prefix: `{"agents":{"mine":{"binary":"mine","egress_hosts":`, path: "$.agents.mine.egress_hosts", suffix: `}}}`},
	} {
		for give, want := range map[string]string{
			`["*.corp.test"]`:        "[0]: \"*.corp.test\" is not a host",
			`["a.test","127.0.0.1"]`: "[1]: \"127.0.0.1\" names the host's own loopback",
			`"a.test"`:               ": want an array",
			over:                     ": 65 entries, over the cap of 64",
		} {
			checkPersonalRefusal(t, key.prefix+give+key.suffix, CodeBadSettings, key.path+want)
		}
	}
}
