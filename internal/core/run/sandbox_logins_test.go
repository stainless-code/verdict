//go:build darwin || linux

package run

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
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

// TestReviewSandboxHidesCopiesBesideALogin reads what a refresh or a backup
// leaves beside a login: a file, a directory, and a link with the copy kept
// elsewhere. A launch reads the copies of its own login and no other.
func TestReviewSandboxHidesCopiesBesideALogin(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	for agent, want := range map[string][]string{
		"claude": {".claude/.credentials.json.backup", "notes"},
		"pi":     {"notes"},
	} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			assertReadsCopies(t, agent, want)
		})
	}
}

// assertReadsCopies runs agent over a home holding copies beside logins and
// fails unless it read exactly want.
func assertReadsCopies(t *testing.T, agent string, want []string) {
	t.Helper()
	home := visibleTempDir(t)
	files := []string{".netrc.backup", ".ssh.old/key", "kept/copy", ".claude/.credentials.json.backup", "notes"}
	for _, file := range files {
		writeUnder(t, home, filepath.FromSlash(file), loginCanary)
	}
	linkCopy(t, home, "kept/copy", ".vault-token.bak")
	_, ref, out := sandboxedRunAs(t, agent, confinedRoot(t), home, loginReader, "1",
		"LOGINS="+strings.Join(append(files, ".vault-token.bak"), ":"))
	if ref != nil || !strings.Contains(out, "logins=tried\n") {
		t.Fatalf("the review did not run: %v\n%s", ref, out)
	}
	if got := readBack(out); !slices.Equal(got, want) {
		t.Errorf("the launch read %q, want %q", got, want)
	}
}

func linkCopy(t *testing.T, home, target, link string) {
	t.Helper()
	if err := os.Symlink(filepath.Join(home, filepath.FromSlash(target)), filepath.Join(home, link)); err != nil {
		t.Error(err)
	}
}

// secondRoundReader owes an invalid review, then reports in the repair round
// which of the logins it can read.
const secondRoundReader = "#!/bin/sh\n" +
	"case \"$*\" in\n" +
	"*'Round 2/2:'*)\n" +
	loginReader + ";;\n" +
	"*)\n" +
	"echo round1=ran\n" +
	"printf '{}' > .verdict/state/42/review.json ;;\n" +
	"esac\n"

// betweenRounds runs then once the first round's launch has returned.
type betweenRounds struct {
	then func()
	capturedHost
}

func (b *betweenRounds) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	res, err := b.capturedHost.Run(ctx, cmd)
	if strings.Contains(res.Stdout, "round1=ran") {
		b.then()
	}
	return res, err
}

// TestReviewSandboxHidesACopyMadeBetweenLaunches proves the credential table
// is read again for each launch: a token refresh during one round leaves a
// copy the next must not read.
func TestReviewSandboxHidesACopyMadeBetweenLaunches(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	root, home := confinedRoot(t), visibleTempDir(t)
	writeUnder(t, home, "notes", loginCanary)
	writeUnder(t, home, filepath.Join("kept", "copy"), loginCanary)
	host := &betweenRounds{then: func() {
		writeUnder(t, home, ".netrc.later", loginCanary)
		linkCopy(t, home, "kept/copy", ".vault-token.later")
	}}
	req := request(root, host)
	req.Agent, req.RoundsRaw = "claude", "2"
	req.LookPath = hostLook(plantStub(t, "claude", secondRoundReader))
	req.Environ = append(req.Environ, "HOME="+home, "PATH="+os.Getenv("PATH"),
		"LOGINS=.netrc.later:.vault-token.later:kept/copy:notes")
	_, ref := Run(t.Context(), req)
	out := host.output()
	if ref != nil || !strings.Contains(out, "logins=tried\n") {
		t.Fatalf("the repair round did not run: %v\n%s", ref, out)
	}
	if got := readBack(out); !slices.Equal(got, []string{"notes"}) {
		t.Errorf("the repair round read %q, want only the file named after no credential", got)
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
