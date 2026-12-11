package backtest

import (
	"os"
	"testing"

	"github.com/stainless-code/verdict/internal/egress"
)

// TestMain answers as the Linux review sandbox's relay when a launch under
// test starts this binary as one; without it the sandbox's probe fails and
// claude's cases refuse review-sandbox-unavailable.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == egress.RelayFlag {
		os.Exit(egress.Relay(os.Args[2:], os.Stderr))
	}
	os.Exit(m.Run())
}
