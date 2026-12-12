package main

import (
	"strings"
	"testing"
)

func TestVerbHelpPrintsOnlyThatVerb(t *testing.T) {
	hermeticEnv(t)
	for _, tc := range []struct {
		want    string
		notWant string
		args    []string
	}{
		{want: "  post  <owner/repo> <pr>", notWant: "  fetch <owner/repo>", args: []string{"post", "--help"}},
		{want: "--review-file", notWant: "  triage <owner/repo>", args: []string{"post", "acme/app", "7", "-h"}},
		{want: "learn --retire <id>", notWant: "  init [", args: []string{"learn", "--help"}},
		{want: "  doctor [--provider github|gitlab|gitcafe|forgejo|bitbucket|azure]", notWant: "usage: verdict", args: []string{"doctor", "--help"}},
	} {
		code, out, derr := runCapture(t, tc.args)
		if code != 0 || derr != "" || !strings.Contains(out, tc.want) || strings.Contains(out, tc.notWant) {
			t.Errorf("%v = exit %d stdout %q stderr %q, want a lone block with %q", tc.args, code, out, derr, tc.want)
		}
	}
	if _, ok := verbHelp([]string{"fetch-local", "a/b", "x", "--", "--help"}); ok {
		t.Error("a --help after -- is a path, not a help request")
	}
	if _, ok := verbHelp([]string{"skill", "--help"}); ok {
		t.Error("skill owns its --help")
	}
	if _, ok := verbHelp([]string{"bogus", "--help"}); ok {
		t.Error("an unknown verb has no block")
	}
}

func TestBacktestHelpNamesTheSnapshotTimeout(t *testing.T) {
	hermeticEnv(t)
	code, out, derr := runCapture(t, []string{"backtest", "--help"})
	const want = "--timeout gives Git snapshot setup and each agent launch separate budgets"
	if code != 0 || derr != "" || !strings.Contains(out, want) {
		t.Errorf("backtest --help = exit %d stderr %q, want stdout containing %q", code, derr, want)
	}
}

func TestVerifyHelpNamesGroupValidationFlags(t *testing.T) {
	hermeticEnv(t)
	code, out, derr := runCapture(t, []string{"verify", "--help"})
	if code != 0 || derr != "" {
		t.Fatalf("verify --help = exit %d stderr %q", code, derr)
	}
	for _, want := range []string{"--group <stableID>", "--command <cmd>", "validation-<group>.json"} {
		if !strings.Contains(out, want) {
			t.Errorf("verify --help misses %q:\n%s", want, out)
		}
	}
}

func TestServeUsageListsEventsRoute(t *testing.T) {
	const want = "    .../findings/{sig}, /v1/events (--no-watch removes it). GET plus HEAD only, no CORS,\n" +
		"    local writes on a loopback bind unless --read-only (the one write-posture flag, shared with\n" +
		"    mcp and lsp; any other --host serves read-only and refuses --allow-post):\n" +
		"    POST /v1/triage and POST /v1/kb/promote (local triage and KB promotion through the\n" +
		"    same services the CLI calls, gated by the per-session X-Verdict-CSRF token\n" +
		"    /v1/health publishes, a present allowlisted Origin, and strict application/json\n" +
		"    bodies); --allow-post (refused with --read-only) adds POST /v1/post/submit, the\n" +
		"    confirmation-gated host posting route through core/post;\n" +
		"    Ctrl-C exits 3.\n"
	if !strings.Contains(usageText(), want) {
		t.Fatalf("serve usage route line = %q, want %q", usageText(), want)
	}
}

func TestFetchUsageNamesAllThreeOverCapExits(t *testing.T) {
	const want = "    diffs over 512000 bytes refuse with a split, narrow, or exclude hint, then the two exclusions that\n" +
		"    fit the review (--ignore <glob>, or a .verdict/ignore pattern committed on the base revision; empty\n" +
		"    diffs warn, never fail). Paths after -- on fetch-local narrow the review to the matching files — they\n" +
		"    select, they never exclude.\n"
	if !strings.Contains(usageText(), want) {
		t.Fatalf("fetch usage over-cap hint = %q, want %q", usageText(), want)
	}
}

func TestFixUsageNamesPromotion(t *testing.T) {
	hermeticEnv(t)
	code, out, derr := runCapture(t, []string{"fix", "--help"})
	if code != 0 || derr != "" {
		t.Fatalf("fix --help = exit %d stderr %q", code, derr)
	}
	for _, want := range []string{"--test <sig> [--commit]", "writes no ledger", "test: regression for <sig>"} {
		if !strings.Contains(out, want) {
			t.Errorf("fix --help misses %q:\n%s", want, out)
		}
	}
}

func TestVerifyHelpNamesTheNetworkOnlyOptIn(t *testing.T) {
	hermeticEnv(t)
	code, out, derr := runCapture(t, []string{"verify", "--help"})
	if code != 0 || derr != "" {
		t.Fatalf("verify --help = exit %d stderr %q", code, derr)
	}
	for _, want := range []string{
		"--sandbox | --sandbox-network-only",
		"--sandbox-network-only is the Linux unshare --net opt-in",
		"no mount, filesystem, or PID isolation",
		"unix sockets (docker.sock, ssh-agent) stay",
		"it is never recorded as sandboxed",
		"no Mach services; writes",
		"refuses bad-flags",
		"sandboxMechanism",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("verify --help misses %q:\n%s", want, out)
		}
	}
}
