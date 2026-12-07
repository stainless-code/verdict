package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/mcp"
)

func mcpTempFiles(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "stdout-*")
	if err != nil {
		t.Fatal(err)
	}
	errOut, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = out.Close()
		_ = errOut.Close()
	})
	return out, errOut
}

func readOutput(t *testing.T, f *os.File) string {
	t.Helper()
	raw, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestMCPHelp proves `verdict mcp --help` documents the transport and the
// top-level review usage block lists the protocol surfaces under no label of
// their own: the pre-1.0 rule covers every verb alike.
func TestMCPHelp(t *testing.T) { //nolint:revive // one help text, asserted line by line
	out, errOut := mcpTempFiles(t)
	code := run([]string{"mcp", "--help"}, out, errOut, os.Getenv, os.ReadFile)
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, readOutput(t, errOut))
	}
	help := readOutput(t, out)
	for _, want := range []string{"verdict mcp", "stdio", "--read-only", "tools/call"} {
		if !strings.Contains(help, want) {
			t.Errorf("help misses %q:\n%s", want, help)
		}
	}
	for _, line := range []string{
		"\n  mcp [--read-only]\n",
		"\n       [--write] [--dry-run] [--json] [--read-only]\n",
		"\n      [--interval <duration>] [--sweep <duration>] [--no-watch] [--read-only] [--json]\n",
	} {
		if !strings.Contains(usageText(), line) {
			t.Errorf("review usage block misses the line %q", line)
		}
	}
	for name, text := range map[string]string{"usage": usageText(), "mcp --help": help, "lsp --help": lspUsageText()} {
		if strings.Contains(strings.ToLower(text), "experimental") {
			t.Errorf("%s labels a surface experimental:\n%s", name, text)
		}
	}
}

// TestMCPUsageError proves unknown transport flags are exit 2 with no
// stdout bytes.
func TestMCPUsageError(t *testing.T) {
	out, errOut := mcpTempFiles(t)
	code := run([]string{"mcp", "--bogus"}, out, errOut, os.Getenv, os.ReadFile)
	if code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if got := readOutput(t, out); got != "" {
		t.Errorf("stdout = %q, want empty", got)
	}
	if got := readOutput(t, errOut); !strings.Contains(got, "unknown flag '--bogus' for mcp") {
		t.Errorf("stderr = %q", got)
	}
}

// TestMCPRetiredFlagsAreUnknown proves --operator is gone, not aliased: the
// one write-posture flag is --read-only, and a script still passing the old
// spelling gets a usage error with nothing served.
func TestMCPRetiredFlagsAreUnknown(t *testing.T) {
	for _, argv := range [][]string{{"mcp", "--operator"}, {"mcp", "--operator", "--read-only"}} {
		out, errOut := mcpTempFiles(t)
		if code := run(argv, out, errOut, os.Getenv, os.ReadFile); code != 2 {
			t.Fatalf("%v exit = %d, want 2", argv, code)
		}
		if got := readOutput(t, out); got != "" {
			t.Errorf("%v stdout = %q, want empty", argv, got)
		}
		if got := readOutput(t, errOut); !strings.Contains(got, "unknown flag '--operator' for mcp (want --read-only)") {
			t.Errorf("%v stderr = %q", argv, got)
		}
	}
}

// TestMCPHelpListsTheRegistry keeps the hand-written tool lists in
// `verdict mcp --help` equal to what the server registers, so a new tool
// cannot ship with a stale help count.
func TestMCPHelpListsTheRegistry(t *testing.T) {
	help := mcpUsageText()
	def := mcp.ToolNames(false)
	if want := fmt.Sprintf("Default tools (%d): ", len(def)); !strings.Contains(help, want) {
		t.Errorf("help misses %q", want)
	}
	flat := strings.Join(strings.Fields(help), " ")
	if !strings.Contains(flat, strings.Join(def, ", ")+".") {
		t.Errorf("help default list != registry %v", def)
	}
	ro := mcp.ToolNames(true)
	slices.Sort(ro)
	_, rest, found := strings.Cut(flat, "--read-only the one write-posture flag (shared with serve and lsp): expose read tools plus record dry_run (")
	list, _, closed := strings.Cut(rest, ")")
	if !found || !closed {
		t.Fatal("help misses the --read-only tool list")
	}
	got := strings.Split(list, ", ")
	slices.Sort(got)
	if !slices.Equal(got, ro) {
		t.Errorf("help read-only list = %v, registry = %v", got, ro)
	}
}

// TestUsageAdvertisesTablePRWaitProviders pins the help line to the provider
// table, so a host cannot be listed before pr-wait can read it.
func TestUsageAdvertisesTablePRWaitProviders(t *testing.T) {
	want := "[--provider " + strings.Join(core.PRWaitProviders(), "|") + "]"
	if !strings.Contains(usageText(), want) || strings.Contains(usageText(), "github|gitlab|forgejo]") {
		t.Fatalf("usage lacks %q", want)
	}
}
