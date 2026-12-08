package agentcatalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// reviewConfigSection is the manual's statement of what a review loads from
// the reviewed tree.
func reviewConfigSection(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "manual.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(string(raw), "\n### Review configuration\n")
	section, _, ended := strings.Cut(after, "\n### ")
	if !found || !ended {
		t.Fatal("the manual has no Review configuration section")
	}
	return section
}

// The manual states what a review loads from the tree, so its section names
// every path the snapshot leaves out and every switch a review launch sets.
func TestManualNamesWhatAReviewLeavesOut(t *testing.T) {
	t.Parallel()
	section := reviewConfigSection(t)
	for _, p := range ProjectConfigPaths() {
		if !strings.Contains(section, "`"+p+"`") {
			t.Errorf("the section does not name %s", p)
		}
	}
	for _, agent := range All() {
		if agent.Launch != nil {
			assertSwitchesNamed(t, section, &agent)
		}
	}
}

// assertSwitchesNamed requires the files only this row leaves out, and each of
// its switches with its source.
func assertSwitchesNamed(t *testing.T, section string, agent *Agent) {
	t.Helper()
	for _, p := range agent.Launch.ReviewOmits.Paths {
		if !strings.Contains(section, "`"+p+"`") {
			t.Errorf("the section does not name %s, which %s's review leaves out", p, agent.Name)
		}
	}
	for _, entry := range agent.Launch.ReviewEnv {
		if !strings.Contains(section, "`"+entry+"`") || !strings.Contains(section, agent.Launch.ReviewEnvCitation) {
			t.Errorf("the section does not name %s's %s and its source", agent.Name, entry)
		}
	}
}
