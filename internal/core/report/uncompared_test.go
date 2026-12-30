package reportcore_test

import (
	"os"
	"strings"
	"testing"

	reportcore "github.com/stainless-code/verdict/internal/core/report"
)

// The editor and the dashboard read a bundle without git. They show it, and
// their yes says that nothing was compared with the checkout.
func TestAYesWithoutGitSaysSo(t *testing.T) {
	for name, source := range map[string]string{
		"staged":         `{"schema_version":"1","kind":"staged","head_sha":"` + strings.Repeat("a", 40) + `","base_sha":"` + strings.Repeat("b", 40) + `"}`,
		"no source.json": "",
	} {
		t.Run(name, func(t *testing.T) { requireUncompared(t, source) })
	}
}

func requireUncompared(t *testing.T, source string) {
	t.Helper()
	req := fixture(t, "[]")
	if err := os.Rename(".verdict/state/5101", ".verdict/state/local-w"); err != nil {
		t.Fatal(err)
	}
	if source != "" {
		writeFile(t, ".verdict/state/local-w/source.json", source)
	}
	req.Pr, req.Commander = "local-w", nil
	gate := runReportChecked(t, req, &reportcore.Flags{Check: "important", Live: "skip"}).Gate
	if !gate.Passed || gate.Note != "not compared with what is checked out" {
		t.Errorf("gate = %+v", gate)
	}
	// This one asks whether the review is still about the checkout.
	runReportChecked(t, req, &reportcore.Flags{Check: "important", Coverage: "warn", Live: "skip"})
}
