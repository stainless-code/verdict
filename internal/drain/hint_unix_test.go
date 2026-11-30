//go:build unix

package drain

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/testkit"
)

// TestDrainHintNamesOnlyDrainsFlagsAndFiles holds drain's `try:` lines against
// what drain really has: it takes --agent and agent arguments but no --print,
// records launcher.json, and drafts drain.replies.json rather than a review.
func TestDrainHintNamesOnlyDrainsFlagsAndFiles(t *testing.T) {
	for _, tc := range []struct {
		code  string
		exit  string
		names []string
	}{
		{code: "agent-failed", exit: "1", names: []string{"--", "--agent", "launcher.json"}},
		{code: "no-review-artifact", exit: "0", names: []string{"--", "--agent", "drain.replies.json", "launcher.json"}},
	} {
		t.Run(tc.code, func(t *testing.T) { checkDrainHint(t, tc.code, tc.exit, tc.names) })
	}
}

// TestDrainAcceptsTheFlagsItsLaunchHintsName keeps the names above honest: a
// flag drain's parser stopped taking must leave its hints too.
func TestDrainAcceptsTheFlagsItsLaunchHintsName(t *testing.T) {
	diag := &strings.Builder{}
	r := &cli.Runner{Diag: diag}
	if _, bad := CheckFlags(r, []string{"--agent", "claude", "--", "--model", "small"}); bad {
		t.Errorf("drain refuses flags its hints name: %s", diag)
	}
}

func checkDrainHint(t *testing.T, wantCode, exit string, names []string) {
	t.Helper()
	root, dir := setupDrainBundle(t)
	installDecliningClaude(t, exit)
	cmdr := &drainHostStub{pageJSON: onePendingPageJSON(), self: "verdict-bot"}
	out, diag, code := runDrainTest(t, root, cmdr, []string{"--agent", "claude"})
	if code != cli.ExitRefused {
		t.Fatalf("exit = %d, want a refusal\n%s", code, diag)
	}
	message := refusalMessage(t, out, wantCode)
	if got := testkit.HintNames(message); !slices.Equal(got, names) {
		t.Errorf("try: line names %q, want %q\n%s", got, names, message)
	}
	tail, err := os.ReadFile(filepath.Join(dir, "launcher.json"))
	if err != nil || !strings.Contains(string(tail), "stub: declined") {
		t.Errorf("launcher.json = %q (%v), want the agent's own words", tail, err)
	}
}

// installDecliningClaude installs a draft agent that refuses on stderr, writes
// nothing, and exits with exit.
func installDecliningClaude(t *testing.T, exit string) {
	t.Helper()
	binDir := t.TempDir()
	script := "#!/bin/sh\necho 'stub: declined' >&2\nexit " + exit + "\n"
	if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func refusalMessage(t *testing.T, out, wantCode string) string {
	t.Helper()
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || env.Error.Code != wantCode {
		t.Fatalf("envelope = %s (%v), want error %s", out, err, wantCode)
	}
	return env.Error.Message
}
