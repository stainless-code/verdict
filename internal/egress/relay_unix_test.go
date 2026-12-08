//go:build unix

package egress_test

import (
	"io"
	"net"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stainless-code/verdict/internal/egress"
)

// The tests below that pass a descriptor run one at a time: it does not close
// on exec, as the sandbox's does not, so a parallel test's agent would inherit
// it, under the very number that test's relay had just closed.

// TestRelayAnswersWithTheAgentsExitStatus: the launch reads the relay's
// status as the agent's.
func TestRelayAnswersWithTheAgentsExitStatus(t *testing.T) {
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
		args := append([]string{passedControl(t), "0", "-", "--"}, tc.argv...)
		if got := egress.Relay(args, io.Discard); got != tc.want {
			t.Errorf("%s: exit = %d, want %d", name, got, tc.want)
		}
	}
}

// TestRelayStartsNoAgentItCannotServe: an agent without its proxy would fail
// somewhere harder to read.
func TestRelayStartsNoAgentItCannotServe(t *testing.T) {
	held, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	busy := strconv.Itoa(portOf(t, held))
	for name, args := range map[string][]string{
		"a taken port":    {passedControl(t), busy, "-", "--", "/bin/sh", "-c", "exit 0"},
		"no descriptor":   {"2000000000", "0", "-", "--", "/bin/sh", "-c", "exit 0"},
		"a path":          {"/nonexistent/proxy.sock", "0", "-", "--", "/bin/sh", "-c", "exit 0"},
		"a standard file": {"0", "0", "-", "--", "/bin/sh", "-c", "exit 0"},
		"by hand":         {"--help"},
	} {
		diag := &strings.Builder{}
		if got := egress.Relay(args, diag); got != 126 || !strings.HasPrefix(diag.String(), "verdict: ") {
			t.Errorf("%s: exit = %d, %q; want 126 and why", name, got, diag)
		}
	}
}

// passedControl is a proxy's inherited end on a descriptor of its own, named as
// the sandbox names it. The relay closes it.
func passedControl(t *testing.T) string {
	t.Helper()
	fd, err := syscall.Dup(int(start(t, egress.Config{}).Control().Fd()))
	if err != nil {
		t.Fatal(err)
	}
	return strconv.Itoa(fd)
}

// TestRelayKeepsItsDescriptorFromTheAgent: the agent speaks to the proxy
// through the relay's ports alone.
func TestRelayKeepsItsDescriptorFromTheAgent(t *testing.T) {
	control := passedControl(t)
	args := []string{control, "0", "-", "--", "/bin/sh", "-c", "if [ -e /dev/fd/" + control + " ]; then exit 9; fi"}
	if got := egress.Relay(args, io.Discard); got != 0 {
		t.Errorf("exit = %d, want 0: the agent inherited descriptor %s", got, control)
	}
}
