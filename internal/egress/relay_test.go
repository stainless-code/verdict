package egress_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/egress"
)

// TestEnvLeavesNoInheritedProxySetting: an inherited NO_PROXY naming a
// provider would send it direct, into a namespace with no route.
func TestEnvLeavesNoInheritedProxySetting(t *testing.T) {
	t.Parallel()
	got := egress.Env([]string{
		"HOME=/h", "NO_PROXY=*", "no_proxy=api.provider.test", "No_Proxy=x", "HTTPS_PROXY=http://theirs:1",
		"https_proxy=http://theirs:1", "all_proxy=socks5://theirs:1", "FTP_PROXY=http://theirs:1",
		"npm_config_https_proxy=http://theirs:1", "NPM_CONFIG_NOPROXY=x", "NODE_USE_ENV_PROXY=0",
	}, "token", nil)
	const proxy, bypass = "http://verdict:token@127.0.0.1:18080", "localhost,127.0.0.1,::1"
	want := []string{
		"HOME=/h",
		"HTTP_PROXY=" + proxy, "HTTPS_PROXY=" + proxy, "ALL_PROXY=" + proxy,
		"http_proxy=" + proxy, "https_proxy=" + proxy, "all_proxy=" + proxy,
		"NO_PROXY=" + bypass, "no_proxy=" + bypass, "NODE_USE_ENV_PROXY=1",
	}
	if !slices.Equal(got, want) {
		t.Errorf("env =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestRelayArgvServesEveryListedPortOnce keeps the proxy's own port clear of
// the listed ones, which the relay listens on too.
func TestRelayArgvServesEveryListedPortOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		port   string
		serve  string
		listed []int
	}{
		{port: "18080", serve: "-"},
		{listed: []int{11434, 11434, 1234}, port: "18080", serve: "11434,1234"},
		{listed: []int{18080, 18081}, port: "18082", serve: "18080,18081"},
	} {
		want := []string{egress.RelayBinary, egress.RelayFlag, egress.RelaySocket, tc.port, tc.serve, "--"}
		if got := egress.RelayArgv(tc.listed); !slices.Equal(got, want) {
			t.Errorf("RelayArgv(%v) = %q, want %q", tc.listed, got, want)
		}
	}
	if got := egress.Env(nil, "t", []int{18080}); !slices.Contains(got, "HTTPS_PROXY=http://verdict:t@127.0.0.1:18081") {
		t.Errorf("env = %q, want the variables on the port the relay argv serves", got)
	}
}
