package agentcatalog

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestSandboxSignInVerifiedRows pins, literally, the rows whose sign-in has
// been run live inside verdict's review sandbox. Every other row's failed
// sandboxed launch names the sandbox as a possible cause, so widening this set
// on documentation alone would silence that hint for a login nobody ran.
func TestSandboxSignInVerifiedRows(t *testing.T) {
	t.Parallel()
	var got []string
	for _, agent := range All() {
		if agent.Launch != nil && agent.Launch.SandboxSignIn == SignInVerified {
			got = append(got, agent.Name)
		}
	}
	want := []string{"claude", "codex", "opencode", "pi"}
	if !slices.Equal(got, want) {
		t.Errorf("verified rows = %q, want %q", got, want)
	}
}

// TestManualSignInStatusCoversTheCatalog keeps the manual's sandboxed sign-in
// status honest: it names every launchable row once, and marks "Verified live
// on macOS on <date>" exactly the rows the catalog does.
func TestManualSignInStatusCoversTheCatalog(t *testing.T) {
	t.Parallel()
	rows, want := catalogSignIns()
	named, verified := manualSignInStatus(t)
	if !slices.Equal(named, rows) {
		t.Errorf("the status section names %q, want every row once: %q", named, rows)
	}
	if !slices.Equal(verified, want) {
		t.Errorf("the status section marks %q verified live, the catalog %q", verified, want)
	}
}

// catalogSignIns is every launchable row and the verified ones, sorted.
func catalogSignIns() (rows, verified []string) {
	for _, agent := range All() {
		if agent.Launch == nil {
			continue
		}
		rows = append(rows, agent.Name)
		if agent.Launch.SandboxSignIn == SignInVerified {
			verified = append(verified, agent.Name)
		}
	}
	slices.Sort(rows)
	slices.Sort(verified)
	return rows, verified
}

// manualSignInStatus reads the manual's status section: every row its table
// and its unprobed list name, and those the table marks verified, sorted.
func manualSignInStatus(t *testing.T) (named, verified []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "manual.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(raw), "\n#### Sandboxed sign-in status\n")
	section, _, _ = strings.Cut(section, "\n### ")
	table, unprobed, listed := strings.Cut(section, "Not probed on either platform:")
	if !found || !listed {
		t.Fatal("the manual lacks the Sandboxed sign-in status section or its unprobed list")
	}
	live := regexp.MustCompile(`^Verified live on macOS on \d{4}-\d{2}-\d{2} *$`)
	for _, m := range regexp.MustCompile("(?m)^\\| `([a-z]+)` +\\| ([^|]+)").FindAllStringSubmatch(table, -1) {
		named = append(named, m[1])
		if live.MatchString(m[2]) {
			verified = append(verified, m[1])
		}
	}
	unprobed, _, _ = strings.Cut(unprobed, ".")
	for _, m := range regexp.MustCompile("`([a-z]+)`").FindAllStringSubmatch(unprobed, -1) {
		named = append(named, m[1])
	}
	slices.Sort(named)
	slices.Sort(verified)
	return named, verified
}
