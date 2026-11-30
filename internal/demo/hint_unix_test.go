//go:build unix

package demo

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testenv"
	"github.com/stainless-code/verdict/internal/testkit"
)

// TestDemoHintNamesOnlyDemosFlagsAndFiles holds demo's `try:` lines against
// what demo really has: no --print and no agent arguments, and a
// launcher.json that outlives the refusal only under --keep.
func TestDemoHintNamesOnlyDemosFlagsAndFiles(t *testing.T) {
	for _, tc := range []struct {
		code  string
		exit  string
		names []string
	}{
		{code: "agent-failed", exit: "1", names: []string{"--agent", "--keep", "launcher.json"}},
		{code: "no-review-artifact", exit: "0", names: []string{"--agent", "--keep", "launcher.json", "review.json"}},
	} {
		t.Run(tc.code, func(t *testing.T) { checkDemoHint(t, tc.code, tc.exit, tc.names) })
	}
}

// checkDemoHint refuses one demo twice, without and with --keep, and holds the
// line against what each run left behind.
func checkDemoHint(t *testing.T, wantCode, exit string, names []string) {
	t.Helper()
	tmp := demoCheckout(t, exit)
	diag := runDecliningDemo(t, wantCode, "--agent", "claude")
	if got := testkit.HintNames(diag); !slices.Equal(got, names) {
		t.Errorf("try: line names %q, want %q\n%s", got, names, diag)
	}
	if left := launcherRecords(t, tmp); len(left) != 0 {
		t.Errorf("a demo without --keep left %q; the hint need not name --keep", left)
	}
	runDecliningDemo(t, wantCode, "--agent", "claude", "--keep")
	assertKeptTail(t, tmp)
}

func assertKeptTail(t *testing.T, tmp string) {
	t.Helper()
	kept := launcherRecords(t, tmp)
	if len(kept) != 1 {
		t.Fatalf("--keep left %q, want one launcher.json", kept)
	}
	raw, err := os.ReadFile(kept[0])
	if err != nil || !strings.Contains(string(raw), "stub: declined") {
		t.Errorf("launcher.json = %q (%v), want the agent's own words", raw, err)
	}
}

// demoCheckout stands the test in a checkout with one uncommitted change, with
// an agent that refuses on stderr, writes nothing, and exits with exit. It
// returns the directory the demo builds its disposable root under.
func demoCheckout(t *testing.T, exit string) string {
	t.Helper()
	repo := t.TempDir()
	notes := filepath.Join(repo, "notes.txt")
	writeDemoFile(t, notes, "old\n", 0o600)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir, cmd.Env = repo, testenv.Base(nil)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("add", "notes.txt")
	git("commit", "-qm", "feat: base")
	writeDemoFile(t, notes, "new\n", 0o600)

	bin := t.TempDir()
	writeDemoFile(t, filepath.Join(bin, "claude"), "#!/bin/sh\necho 'stub: declined' >&2\nexit "+exit+"\n", 0o700)
	tmp := t.TempDir()
	t.Chdir(repo)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TMPDIR", tmp)
	return tmp
}

func writeDemoFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// runDecliningDemo runs the adapter and returns what it printed for the
// refusal it must end in.
func runDecliningDemo(t *testing.T, wantCode string, args ...string) string {
	t.Helper()
	r, out, diag := newRunner(t, false)
	env := map[string]string{"HOME": os.Getenv("HOME"), "XDG_CONFIG_HOME": os.Getenv("XDG_CONFIG_HOME")}
	code := Run(t.Context(), r, args, readcommon.Request{Runtime: &core.Runtime{Env: env}})
	if code != cli.ExitRefused || r.RefusalCode() != wantCode {
		t.Fatalf("demo %q = %d %q, want a %s refusal\nstdout: %s\nstderr: %s",
			args, code, r.RefusalCode(), wantCode, out, diag)
	}
	return diag.String()
}

func launcherRecords(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == "launcher.json" {
			found = append(found, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}
