//go:build unix

package drain

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	skillfs "github.com/stainless-code/verdict"
	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	draincore "github.com/stainless-code/verdict/internal/core/drain"
	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/testenv"
)

func TestRunAgentAndPostComposesOneRun(t *testing.T) {
	root, dir := setupDrainBundle(t)
	installStubClaude(t)
	cmdr := &drainHostStub{pageJSON: onePendingPageJSON(), self: "verdict-bot"}
	out, diag, code := runDrainTest(t, root, cmdr, []string{"--agent", "claude", "--post"})
	if code != cli.ExitOK {
		t.Fatalf("Run exit = %d, out=%s, diag=%s", code, out, diag)
	}
	assertOneRunPosted(t, out, dir, cmdr)
}

// isolateAgentEnv keeps a draft launch, which inherits the process
// environment, inside the test. HOME is replaced too: with the relocations
// cleared, claude's state directories are created below it, and it would
// otherwise be the developer's own.
func isolateAgentEnv(t *testing.T) {
	t.Helper()
	testenv.ClearAgentEnv(t)
	t.Setenv("HOME", t.TempDir())
}

func installStubClaude(t *testing.T) {
	t.Helper()
	isolateAgentEnv(t)
	binDir := t.TempDir()
	script := `#!/bin/sh
set -eu
prompt=""
for arg in "$@"; do prompt="$arg"; done
target="${prompt#*Write exactly one file, }"
target="${target%%,*}"
plan_dir="$(dirname "$target")"
digest="$(sed -n 's/.*"plan_digest": *"\([^"]*\)".*/\1/p' "$plan_dir/drain.json" | head -n 1)"
printf '{"schema_version":"1","plan_digest":"%s","replies":[{"thread_id":"PRRT_1","waiting_comment_id":"102","disposition":"answer","body":"Answer one."}]}\n' "$digest" >"$target"
`
	if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func assertOneRunPosted(t *testing.T, out, dir string, cmdr *drainHostStub) {
	t.Helper()
	var env struct {
		Data  *draincore.File `json:"data"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("decode envelope: %v\n%s", err, out)
	}
	if env.Error != nil || env.Data == nil || env.Data.Drafts == nil || env.Data.Drafts.Count != 1 {
		t.Fatalf("envelope = %+v", env)
	}
	if len(env.Data.Posted) != 1 || env.Data.Posted[0].ThreadID != "PRRT_1" || env.Data.Posted[0].ReplyID != "501" {
		t.Fatalf("posted = %+v, want 1 posted reply 501", env.Data.Posted)
	}
	assertOneRunLedgerAndCalls(t, dir, cmdr)
}

func assertOneRunLedgerAndCalls(t *testing.T, dir string, cmdr *drainHostStub) {
	t.Helper()
	if cmdr.postCount("PRRT_1") != 1 {
		t.Errorf("host post calls = %d, want 1 (calls=%v)", cmdr.postCount("PRRT_1"), cmdr.calls)
	}
	assertSingleRefreshHostReads(t, cmdr.callLog())
	entries, err := ReadLedger(filepath.Join(dir, draincore.KeyLedgerJSON))
	if err != nil || len(entries) != 1 || entries[0].ReplyID != "501" {
		t.Errorf("ledger = %+v, err=%v", entries, err)
	}
}

func assertSingleRefreshHostReads(t *testing.T, calls []string) {
	t.Helper()
	graphqlReads, userReads := countRefreshHostReads(calls)
	if graphqlReads != 2 || userReads != 2 {
		t.Errorf("host reads = (graphql:%d, user:%d), want (2, 2); calls=%v", graphqlReads, userReads, calls)
	}
}

func countRefreshHostReads(calls []string) (int, int) {
	graphqlReads := 0
	userReads := 0
	for _, call := range calls {
		if strings.Contains(call, "api graphql") && !strings.Contains(call, "resolveReviewThread") {
			graphqlReads++
		}
		if strings.Contains(call, "api user --jq .login") {
			userReads++
		}
	}
	return graphqlReads, userReads
}

func onePendingPageJSON() string {
	return `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[
		{"id":"PRRT_1","isResolved":false,"isOutdated":false,"path":"a.go","line":10,"startLine":null,"diffSide":"RIGHT","comments":{"totalCount":2,"nodes":[
			{"id":"101","databaseId":101,"author":{"__typename":"Bot","login":"verdict-bot"},"body":"finding\n\n<!-- verdict-finding sig=6c3ee749e3d1f97870c9e8b5c1171fae2cb9ff4e -->","createdAt":"2026-11-01T00:00:00Z","url":"https://example.invalid/101"},
			{"id":"102","databaseId":102,"author":{"__typename":"User","login":"alice"},"body":"why?","createdAt":"2026-11-02T00:00:00Z","url":"https://example.invalid/102"}
		]}}
	]}}}}}`
}

// installProcedureCheckingClaude installs a draft stub that derives the
// Procedure path from the directive it receives and records whether that file
// matches the expected bytes while the agent runs. It returns the file the
// stub records into.
func installProcedureCheckingClaude(t *testing.T, expected []byte) string {
	t.Helper()
	isolateAgentEnv(t)
	binDir := t.TempDir()
	script := `#!/bin/sh
set -eu
prompt=""
for arg in "$@"; do prompt="$arg"; done
proc="$(printf '%s\n' "$prompt" | tr -d '\140' | sed -n 's/.*Read \([^ ]*\) first;.*/\1/p' | head -n 1)"
if [ -z "$proc" ]; then printf 'no-path\n' >"$VERDICT_TEST_PROCEDURE_PROBE"; exit 2; fi
if cmp -s "$proc" "$VERDICT_TEST_EXPECTED_PROCEDURE"; then
  printf 'ok\n' >"$VERDICT_TEST_PROCEDURE_PROBE"
else
  printf 'mismatch\n' >"$VERDICT_TEST_PROCEDURE_PROBE"
fi
target="${prompt#*Write exactly one file, }"
target="${target%%,*}"
plan_dir="$(dirname "$target")"
digest="$(sed -n 's/.*"plan_digest": *"\([^"]*\)".*/\1/p' "$plan_dir/drain.json" | head -n 1)"
printf '{"schema_version":"1","plan_digest":"%s","replies":[{"thread_id":"PRRT_1","waiting_comment_id":"102","disposition":"answer","body":"Answer one."},{"thread_id":"PRRT_2","waiting_comment_id":"202","disposition":"withdraw","body":"Answer two."}]}\n' "$digest" >"$target"
`
	if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	// After the isolation, which would otherwise clear the relocation.
	return procedureProbe(t, expected)
}

// literalDrainProcedure is the fact-aware drain assembly the dry run writes:
// the shared core plus the prior-threads section from its refreshed feed.
func literalDrainProcedure(t *testing.T) []byte {
	t.Helper()
	var out []byte
	for i, name := range []string{
		"prompts/handoff/role-method.md", "prompts/handoff/replies-contract.md",
		"prompts/handoff/capability-map.md", "prompts/handoff/threads.md",
	} {
		if i > 0 {
			out = append(out, '\n')
		}
		raw, err := skillfs.Read(name)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, raw...)
	}
	return out
}

func procedureProbe(t *testing.T, expected []byte) string {
	t.Helper()
	// The draft launch runs in the OS review sandbox, which lets claude
	// write only its snapshot, TMPDIR, and its own data, and on Linux hides
	// the rest of /tmp: the expected bytes and the probe both live in its
	// debug directory, relocated into the test by CLAUDE_CONFIG_DIR.
	state := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", state)
	if err := os.Mkdir(filepath.Join(state, "debug"), 0o700); err != nil {
		t.Fatal(err)
	}
	expectedPath := filepath.Join(state, "debug", "expected.procedure")
	if err := os.WriteFile(expectedPath, expected, 0o600); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(state, "debug", "probe")
	t.Setenv("VERDICT_TEST_EXPECTED_PROCEDURE", expectedPath)
	t.Setenv("VERDICT_TEST_PROCEDURE_PROBE", probe)
	return probe
}

func assertProcedureProbe(t *testing.T, probe string) {
	t.Helper()
	raw, err := os.ReadFile(probe)
	if err != nil {
		t.Fatalf("draft stub never reported: %v", err)
	}
	if got := strings.TrimSpace(string(raw)); got != "ok" {
		t.Errorf("draft stub procedure probe = %q, want ok", got)
	}
}

func runDryDraft(t *testing.T, root string, cmdr *drainHostStub) (string, string, int) {
	t.Helper()
	return runDrainTest(t, root, cmdr, []string{"--agent", "claude", "--post", "--dry-run"})
}

func TestDryRunDraftGetsBundleProcedureBeforeAgent(t *testing.T) {
	root, dir := setupDrainBundle(t)
	want := literalDrainProcedure(t)
	probe := installProcedureCheckingClaude(t, want)
	// The first pass pins the exact feed and plan bytes a drain refresh writes;
	// the second pass proves the dry run rewrites them byte-identically.
	var before map[string][]byte
	for pass := range 2 {
		cmdr := &drainHostStub{pageJSON: twoPendingPageJSON(), self: "verdict-bot", forbidWrites: forbidHostWrites(t)}
		out, diag, code := runDryDraft(t, root, cmdr)
		if code != cli.ExitOK {
			t.Fatalf("exit = %d, out=%s diag=%s", code, out, diag)
		}
		if pass == 0 {
			before = snapshotFiles(t, dir, draincore.KeyLedgerJSON, draincore.KeyPlanJSON, threadscore.KeyThreadsJSON)
		}
	}
	assertProcedureProbe(t, probe)
	assertFilesUnchanged(t, dir, before)
}

func TestDryRunDraftLeavesExistingBundleProcedureByteIdentical(t *testing.T) {
	root, dir := setupDrainBundle(t)
	sentinel := []byte("operator-local procedure\n")
	if err := os.WriteFile(filepath.Join(dir, draincore.KeyProcedureMD), sentinel, 0o600); err != nil {
		t.Fatal(err)
	}
	probe := installProcedureCheckingClaude(t, sentinel)
	var before map[string][]byte
	for pass := range 2 {
		cmdr := &drainHostStub{pageJSON: twoPendingPageJSON(), self: "verdict-bot", forbidWrites: forbidHostWrites(t)}
		out, diag, code := runDryDraft(t, root, cmdr)
		if code != cli.ExitOK {
			t.Fatalf("exit = %d, out=%s diag=%s", code, out, diag)
		}
		if pass == 0 {
			before = snapshotFiles(t, dir, draincore.KeyProcedureMD, draincore.KeyLedgerJSON,
				draincore.KeyPlanJSON, threadscore.KeyThreadsJSON)
		}
	}
	assertProcedureProbe(t, probe)
	assertFilesUnchanged(t, dir, before)
}

type resolvingDraftHost struct {
	drainHostStub
	reads int
}

func (s *resolvingDraftHost) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if strings.Contains(strings.Join(cmd.Argv, " "), "api graphql") {
		s.reads++
		if s.reads == 2 {
			s.pageJSON = strings.ReplaceAll(s.pageJSON, `"isResolved":false`, `"isResolved":true`)
		}
	}
	return s.drainHostStub.Run(ctx, cmd)
}

func TestAgentPostSkipsThreadResolvedDuringDrafting(t *testing.T) {
	root, _ := setupDrainBundle(t)
	installStubClaude(t)
	cmdr := &resolvingDraftHost{}
	cmdr.pageJSON = onePendingPageJSON()
	cmdr.self = "verdict-bot"
	out, diag, code := runDrainTest(t, root, cmdr, []string{"--agent", "claude", "--post"})
	if code != cli.ExitOK {
		t.Fatalf("exit = %d, %s %s", code, out, diag)
	}
	if got := cmdr.postCount("PRRT_1"); got != 0 {
		t.Fatalf("posts = %d, want 0 for resolved thread", got)
	}
}

// SimulatesProcesses marks a test double: it starts no host process,
// so no review launch through it is OS-sandboxed.
func (*resolvingDraftHost) SimulatesProcesses() bool { return true }
