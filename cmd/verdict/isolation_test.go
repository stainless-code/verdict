package main

import (
	"fmt"
	"os"
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

const (
	envSignalChild = "VERDICT_TEST_SIGNAL_CHILD"
	envMCPChild    = "VERDICT_TEST_MCP_CHILD"
)

func TestMain(m *testing.M) {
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
