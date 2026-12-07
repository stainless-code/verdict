package agentcatalog

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// TestVerifiedEgressRows pins, literally, the rows a Linux review runs and the
// hosts each may reach. A row or host added here without having been seen
// through the proxy opens a way out for whatever that agent is talked into.
func TestVerifiedEgressRows(t *testing.T) {
	t.Parallel()
	want := map[string][]string{
		"claude": {"api.anthropic.com:443", "platform.claude.com:443"},
		"codex":  {"api.openai.com:443", "chatgpt.com:443", "auth.openai.com:443"},
		"opencode": {
			"opencode.ai:443", "models.opencode.ai:443", "api.anthropic.com:443", "platform.claude.com:443",
			"api.openai.com:443", "chatgpt.com:443", "auth.openai.com:443",
		},
		"pi": {"api.anthropic.com:443", "platform.claude.com:443", "api.openai.com:443", "chatgpt.com:443", "auth.openai.com:443"},
	}
	got := egressRows(t)
	if !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("rows with egress hosts = %v\nwant %v", got, want)
	}
}

// egressRows is every row that carries egress settings, each checked for a
// citation and canonical hosts.
func egressRows(t *testing.T) map[string][]string {
	t.Helper()
	rows := map[string][]string{}
	for _, agent := range All() {
		if agent.Launch == nil || agent.Launch.EgressHosts == nil && agent.Launch.EgressEnv == nil {
			continue
		}
		rows[agent.Name] = agent.Launch.EgressHosts
		checkEgressRow(t, agent.Name, agent.Launch)
	}
	return rows
}

func checkEgressRow(t *testing.T, name string, row *Launch) {
	t.Helper()
	if row.EgressCitation == "" {
		t.Errorf("%s: egress hosts with no citation", name)
	}
	for _, host := range row.EgressHosts {
		if address, why := EgressHost(host); why != "" || address != host {
			t.Errorf("%s: %q reads as %q %s, want it already canonical", name, host, address, why)
		}
	}
}

// TestEgressHost: an entry opens exactly one destination, never a pattern and
// never the host's own loopback.
func TestEgressHost(t *testing.T) {
	t.Parallel()
	for entry, want := range map[string]string{
		"api.provider.test":     "api.provider.test:443",
		"API.Provider.Test.":    "api.provider.test:443",
		"llm.corp.test:8443":    "llm.corp.test:8443",
		"my_gateway:80":         "my_gateway:80",
		"10.1.2.3":              "10.1.2.3:443",
		"fd00::1":               "[fd00::1]:443",
		"[fd00::1]:8443":        "[fd00::1]:8443",
		"xn--bcher-kva.example": "xn--bcher-kva.example:443",
		"0xgateway":             "0xgateway:443",
		"api.0xg":               "api.0xg:443",
		"100.64.0.1:8443":       "100.64.0.1:8443",
		"2001:0DB8:0::1":        "[2001:db8::1]:443",
		"[::ffff:10.1.2.3]:80":  "10.1.2.3:80",
		"64:ff9b::808:808":      "[64:ff9b::808:808]:443",
	} {
		if got, why := EgressHost(entry); got != want || why != "" {
			t.Errorf("EgressHost(%q) = %q %q, want %q", entry, got, why, want)
		}
	}
}

// TestEgressHostRefusals: what is not one destination opens nothing.
func TestEgressHostRefusals(t *testing.T) {
	t.Parallel()
	const shape, port, loopback = "is not a host", "needs a port", "sandbox.loopback_ports"
	const never, unspecified = "never connects to", "is an unspecified address"
	for entry, want := range map[string]string{
		"": shape, "*": shape, "*.provider.test": shape, "https://provider.test": port,
		"provider.test/v1": shape, "user@provider.test": shape, "a b": shape, "-a.test": shape,
		"provider.test:0": port, "provider.test:65536": port, "provider.test:https": port,
		"provider.test:0443": port, "127.1": shape, "2130706433": shape, "0x7f000001": shape,
		"a:b:c":     shape,
		"localhost": loopback, "LocalHost:11434": loopback, "api.localhost": loopback,
		"127.0.0.1": loopback, "127.9.9.9:80": loopback, "::1": loopback, "[::ffff:127.0.0.1]": loopback,
		"0.0.0.0": unspecified, "[::]:11434": unspecified,
		"0xdead": shape, "127.0.0.0x1": shape, "100.100.100.200": never, "64:ff9b::6464:64c8": never, "ip6-localhost": loopback, "ip6-loopback:80": loopback,
		"localhost.localdomain": loopback, "localhost6": loopback,
		"[provider.test]": shape, "[provider.test]:443": shape, "[10.1.2.3]": shape, "provider.test]": shape,
		"[fd00::1": shape, "2001:db8::1%eth0": shape,
		"169.254.169.254": never, "[fe80::1]:443": never, "224.0.0.1": never, "0.1.2.3": never,
		"fd00:ec2::254": never, "[fd20:ce::254]:80": never, "64:ff9b::7f00:1": never,
		"64:ff9b::a9fe:a9fe": never, "64:ff9b:1::808:808": never,
	} {
		if got, why := EgressHost(entry); got != "" || !strings.Contains(why, want) {
			t.Errorf("EgressHost(%q) = %q %q, want a refusal saying %q", entry, got, why, want)
		}
	}
}
