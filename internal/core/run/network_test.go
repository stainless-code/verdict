package run

import (
	"context"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
)

func linuxOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skipf("only the Linux review sandbox takes the network away; this is %s", runtime.GOOS)
	}
}

// TestLinuxReviewRefusesAnUnverifiedAgent: in its own network the agent might
// not reach its model, and the host's network would reopen what the namespace
// closes, so nothing starts.
func TestLinuxReviewRefusesAnUnverifiedAgent(t *testing.T) {
	t.Parallel()
	linuxOnly(t)
	req, cmdr := sandboxRequest(t, "agy", lookEverything)
	req.AllowAgentTooling = true
	_, ref := Run(t.Context(), req)
	assertUnavailable(t, ref, "agy is not verified to reach its model through verdict's proxy there; "+
		"review with claude, codex, opencode, pi")
	assertUnavailable(t, ref, "--allow-unsandboxed-review")
	if cmdr.calls != 0 || cmdr.probes != 0 {
		t.Errorf("agent runs = %d, probes = %d; want nothing started", cmdr.calls, cmdr.probes)
	}

	render, _ := sandboxRequest(t, "agy", lookEverything)
	render.Print = true
	assertPosture(t, runBoxed(t, render), "none", "unavailable")

	bare, _ := sandboxRequest(t, "agy", lookEverything)
	bare.AllowAgentTooling, bare.AllowUnsandboxedReview = true, true
	assertPosture(t, runBoxed(t, bare), "none", "unsandboxed")
}

// runPrefsAgent launches an operator-defined agent naming hosts.
func runPrefsAgent(t *testing.T, hosts []string) (*core.RunResponse, *core.RefusalError, *hostScripted) {
	t.Helper()
	req, cmdr := sandboxRequest(t, "mine", lookEverything)
	req.AllowAgentTooling = true
	resp, ref := WithAgents(t.Context(), req, []config.PersonalAgent{{
		Name: "mine", Binary: "mine", EgressHosts: hosts,
	}})
	return resp, ref, cmdr
}

// TestLinuxReviewRefusesAPrefsAgentWithoutHosts: nothing says its client
// honors the proxy.
func TestLinuxReviewRefusesAPrefsAgentWithoutHosts(t *testing.T) {
	t.Parallel()
	linuxOnly(t)
	_, ref, cmdr := runPrefsAgent(t, nil)
	assertUnavailable(t, ref, "name its provider hosts under agents.mine.egress_hosts")
	if cmdr.calls != 0 {
		t.Errorf("the agent ran %d time(s) after the refusal", cmdr.calls)
	}
}

// TestLinuxReviewRunsAPrefsAgentThatNamesItsHosts: naming them is the
// operator's statement that the client honors the proxy.
func TestLinuxReviewRunsAPrefsAgentThatNamesItsHosts(t *testing.T) {
	t.Parallel()
	linuxOnly(t)
	resp, ref, cmdr := runPrefsAgent(t, []string{"api.provider.test:443"})
	if ref != nil {
		t.Fatalf("Run refused: %v", ref)
	}
	assertPosture(t, resp, "bwrap", "sandboxed")
	if argv := strings.Join(cmdr.cmd.Argv, " "); !strings.Contains(argv, " --unshare-net ") {
		t.Errorf("launch argv shares the host's network: %s", argv)
	}
	got := hostsandbox.EnvLookup(cmdr.cmd.Env, "HTTPS_PROXY")
	if !strings.HasPrefix(got, "http://verdict:") || !strings.HasSuffix(got, "@127.0.0.1:18080") {
		t.Errorf("HTTPS_PROXY = %q, want the relay with the launch's token", got)
	}
}

// TestLinuxReviewRefusesAPrivilegedLoopbackPort: the relay could not serve it,
// and dropping it would strand a review that needs the service.
func TestLinuxReviewRefusesAPrivilegedLoopbackPort(t *testing.T) {
	t.Parallel()
	linuxOnly(t)
	req, cmdr := sandboxRequest(t, "pi", lookEverything)
	writeUnder(t, hostsandboxEnv(req.Environ, "HOME"), ".config/verdict/settings.json",
		`{"sandbox":{"loopback_ports":[11434,80]}}`)
	_, ref := Run(t.Context(), req)
	assertUnavailable(t, ref, "sandbox.loopback_ports lists 80")
	if cmdr.calls != 0 || cmdr.probes != 0 {
		t.Errorf("agent runs = %d, probes = %d; want nothing started", cmdr.calls, cmdr.probes)
	}
}

// TestLinuxRenderRefusesAProxyItCannotChain: a render that says sandboxed
// would promise a launch that refuses.
func TestLinuxRenderRefusesAProxyItCannotChain(t *testing.T) {
	t.Parallel()
	linuxOnly(t)
	req, _ := sandboxRequest(t, "pi", lookEverything)
	req.Environ = append(req.Environ, "ALL_PROXY=socks5://proxy.test:1080")
	req.Print = true
	_, ref := Run(t.Context(), req)
	assertUnavailable(t, ref, "ALL_PROXY must name an http or https proxy")
}

// noNetworkNamespace is a host whose bubblewrap sandboxes files but cannot
// make a network namespace.
type noNetworkNamespace struct{ *hostScripted }

func (n noNetworkNamespace) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if isProbe(cmd.Argv) && slices.Contains(cmd.Argv, "--unshare-net") {
		return core.Result{ExitCode: 1, Stderr: "bwrap: Creating new namespace failed"}, nil
	}
	return n.hostScripted.Run(ctx, cmd)
}

// TestLinuxReviewRefusesAHostWithoutNetworkNamespaces: claude would otherwise
// trade the file sandbox it can still have for none, in the host's network.
func TestLinuxReviewRefusesAHostWithoutNetworkNamespaces(t *testing.T) {
	t.Parallel()
	linuxOnly(t)
	req, cmdr := sandboxRequest(t, "claude", lookEverything)
	req.Commander = noNetworkNamespace{cmdr}
	_, ref := Run(t.Context(), req)
	assertUnavailable(t, ref, "cannot give the review a network of its own (exit 1: bwrap: Creating new namespace failed)")
	if cmdr.calls != 0 {
		t.Errorf("the agent ran %d time(s) after the refusal", cmdr.calls)
	}
}

// TestOwnNetworkJoinsTheRowsHostsAndTheOperators resolves what one launch's
// proxy allows.
func TestOwnNetworkJoinsTheRowsHostsAndTheOperators(t *testing.T) {
	t.Parallel()
	row := &agentcatalog.Launch{EgressHosts: []string{"api.provider.test"}}
	box := &reviewBox{loopbackPorts: []int{1024}}
	if err := box.ownNetwork(row, []string{"gateway.corp.test:8443"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{"api.provider.test:443", "gateway.corp.test:8443"}; !slices.Equal(box.egressHosts, want) {
		t.Errorf("allowed = %q, want %q", box.egressHosts, want)
	}
	if box.relayBinary == "" || box.relaySocket != relaySocketPlaceholder {
		t.Errorf("relay = %q on %q, want verdict's own binary and a placeholder", box.relayBinary, box.relaySocket)
	}
}

// TestOwnNetworkRefusesWhatItCannotServe fails closed on a port or host the
// proxy could not honor.
func TestOwnNetworkRefusesWhatItCannotServe(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		want  string
		ports []int
		hosts []string
		env   []string
	}{
		{want: "can only forward ports from 1024 up", ports: []int{1023}},
		{want: `the egress host "*" is not a host`, hosts: []string{"*"}},
		{want: "ALL_PROXY must name an http or https proxy", env: []string{"ALL_PROXY=socks5://proxy.test:1080"}},
	} {
		box := &reviewBox{loopbackPorts: tc.ports}
		if err := box.ownNetwork(&agentcatalog.Launch{}, tc.hosts, nil, tc.env); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ownNetwork = %v, want %q", err, tc.want)
		}
	}
}

// TestTurnedAwayConnectionsAreWarned: a review that lost its model to the
// proxy must say which way it lost it.
func TestTurnedAwayConnectionsAreWarned(t *testing.T) {
	t.Parallel()
	st := &state{req: &core.RunRequest{}}
	st.warnTurnedAway("pi", nil, 0)
	if len(st.warnings) != 0 {
		t.Fatalf("warnings = %q, want none for a launch nothing was kept from", st.warnings)
	}
	st.warnTurnedAway("pi", []string{"a.test:443"}, 2)
	got := strings.Join(st.warnings, "\n")
	for _, want := range []string{"refused pi a connection to a.test:443", "turned away 2 connection(s) from pi"} {
		if !strings.Contains(got, want) {
			t.Errorf("warnings = %q, want %q", got, want)
		}
	}
}
