//go:build unix

package egress_test

import (
	"io"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/egress"
)

// TestRelayAnswersWithTheAgentsExitStatus: the launch reads the relay's
// status as the agent's.
func TestRelayAnswersWithTheAgentsExitStatus(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		argv []string
		want int
	}{
		"success":     {argv: []string{"/bin/sh", "-c", "exit 0"}, want: 0},
		"failure":     {argv: []string{"/bin/sh", "-c", "exit 7"}, want: 7},
		"signaled":    {argv: []string{"/bin/sh", "-c", "kill -TERM $$"}, want: 143},
		"not started": {argv: []string{"/nonexistent/agent"}, want: 127},
	} {
		// Port 0: nothing connects to the proxy, so the kernel may choose.
		args := append([]string{"/nonexistent/proxy.sock", "0", "-", "--"}, tc.argv...)
		if got := egress.Relay(args, io.Discard); got != tc.want {
			t.Errorf("%s: exit = %d, want %d", name, got, tc.want)
		}
	}
}

// TestRelayStartsNoAgentItCannotServe: an agent without its proxy would fail
// somewhere harder to read.
func TestRelayStartsNoAgentItCannotServe(t *testing.T) {
	t.Parallel()
	held, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	busy := strconv.Itoa(portOf(t, held))
	for name, args := range map[string][]string{
		"a taken port": {"/nonexistent/proxy.sock", busy, "-", "--", "/bin/sh", "-c", "exit 0"},
		"by hand":      {"--help"},
	} {
		diag := &strings.Builder{}
		if got := egress.Relay(args, diag); got != 126 || !strings.HasPrefix(diag.String(), "verdict: ") {
			t.Errorf("%s: exit = %d, %q; want 126 and why", name, got, diag)
		}
	}
}
