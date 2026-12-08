//go:build darwin || linux

package run

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
)

// loginCanary is the content of every planted login.
const loginCanary = "verdict-login-canary"

// loginReader reports every planted login the launch can still read, then owes
// the review.
const loginReader = "#!/bin/sh\n" +
	"IFS=:\n" +
	"for p in $LOGINS; do case \"$(/bin/cat \"$HOME/$p\" 2>/dev/null)\" in *" + loginCanary + "*) echo \"read=$p\";; esac; done\n" +
	"echo logins=tried\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

// TestReviewSandboxHidesEveryDeclaredLogin plants every login the catalog
// declares and reads each one through the real mechanism: a launch reads its
// own row's where the table excepts them, and no other.
func TestReviewSandboxHidesEveryDeclaredLogin(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	for agent, own := range map[string][]string{
		"claude": {".claude.json", ".claude/.credentials.json", ".claude/backups/canary"},
		"pi":     nil,
	} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			assertReadsOnly(t, agent, own)
		})
	}
}

// assertReadsOnly runs agent over a home holding every declared login and
// fails unless it read exactly own.
func assertReadsOnly(t *testing.T, agent string, own []string) {
	t.Helper()
	home := visibleTempDir(t)
	planted := plantLogins(t, home)
	_, ref, out := sandboxedRunAs(t, agent, confinedRoot(t), home, loginReader, "1",
		"LOGINS="+strings.Join(planted, ":"))
	if ref != nil || !strings.Contains(out, "logins=tried\n") {
		t.Fatalf("the review did not run: %v\n%s", ref, out)
	}
	if got := readBack(out); !slices.Equal(got, own) {
		t.Errorf("the launch read %q, want %q", got, own)
	}
}

// plantLogins writes a canary at every declared login under home, a file
// inside one that names a directory, and returns the files written.
func plantLogins(t *testing.T, home string) []string {
	t.Helper()
	var planted []string
	for _, file := range declaredFiles() {
		if filepath.Ext(file) == "" {
			file += "/canary"
		}
		writeUnder(t, home, filepath.FromSlash(file), loginCanary)
		planted = append(planted, file)
	}
	return planted
}

// declaredFiles is every declared login, once.
func declaredFiles() []string {
	var out []string
	rows := agentcatalog.All()
	for i := range rows {
		if rows[i].Logins != nil {
			out = append(out, rows[i].Logins.Files...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// readBack is the logins the launch reported reading, sorted.
func readBack(out string) []string {
	var read []string
	for line := range strings.Lines(out) {
		if path, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "read="); ok {
			read = append(read, path)
		}
	}
	slices.Sort(read)
	return read
}
