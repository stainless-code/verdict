package main

import (
	"fmt"
	"os"
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

// The markers of the children this suite re-executes. They live here because
// TestMain, which every platform builds, reads them.
const (
	envSignalChild = "VERDICT_TEST_SIGNAL_CHILD"
	envMCPChild    = "VERDICT_TEST_MCP_CHILD"
)

// TestMain keeps the verbs the suite runs in-process off the caller's home: a
// journal would otherwise land under the caller's XDG_STATE_HOME, and an
// unwritable one adds a warning to the stderr a test pins.
func TestMain(m *testing.M) {
	// A child runs on the environment its parent built, and exits from inside
	// its test, before any cleanup.
	if os.Getenv(envSignalChild) != "" || os.Getenv(envMCPChild) != "" {
		os.Exit(m.Run())
	}
	remove, err := testenv.IsolateHome()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	code := m.Run()
	remove()
	os.Exit(code)
}
