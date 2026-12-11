package loopcore

import (
	"os"
	"testing"

	"github.com/stainless-code/verdict/internal/egress"
	"github.com/stainless-code/verdict/internal/testenv"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == egress.RelayFlag {
		os.Exit(egress.Relay(os.Args[2:], os.Stderr))
	}
	os.Exit(testenv.Main(m))
}
