package core

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/golden"
)

// TestHintForSpendAndBudget proves the two spend refusals keep distinct
// hints: the personal ceiling names the operator limit and the consent
// override, while the ordinary estimate guard keeps its budget hint.
func TestHintForSpendAndBudget(t *testing.T) {
	cases := []struct {
		name string
		code string
		want []string
		deny []string
	}{
		{
			name: "personal ceiling",
			code: "spend-capped",
			want: []string{"--consent-over-budget", "personal spend ceiling", "operator settings", "monthly_budget_usd"},
			deny: []string{"REVIEW_BUDGET_USD", "budget_usd default"},
		},
		{
			name: "ordinary estimate guard",
			code: "budget-exceeded",
			want: []string{"--consent-over-budget", "REVIEW_BUDGET_USD"},
			deny: []string{"personal spend ceiling", "operator settings"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertHintFragments(t, HintFor(tc.code), tc.code, tc.want, tc.deny)
		})
	}
}

// TestHintForPackSources proves a refused git source points at the allowlist
// forms instead of pack.json, that it names the token rule, and that a refused
// lock row points at pack add.
func TestHintForPackSources(t *testing.T) {
	assertHintFragments(t, HintFor("bad-pack-source"), "bad-pack-source",
		[]string{
			"https://host/path", "no userinfo", "ssh://user@host/path", "user@host:path",
			"a token in the URL, ref, or path is recorded in the committed lock", "an ssh key",
		},
		[]string{"pack.json"})
	assertHintFragments(t, HintFor("bad-lock-source"), "bad-lock-source",
		[]string{"verdict pack add", "verdict.lock"},
		[]string{"pack.json"})
}

// TestRefusalHintForReservedNamespaceSaysRename proves a reserved-namespace
// bad-pack refusal tells the operator to rename the pack, while a plain
// bad-pack keeps the schema line.
func TestRefusalHintForReservedNamespaceSaysRename(t *testing.T) {
	reserved := RefusalHint(&RefusalError{Code: "bad-pack", ReservedNamespace: true})
	assertHintFragments(t, reserved, "reserved bad-pack",
		[]string{"rename the pack", "own namespace", "verdict/ is reserved", "verdict.lock entry", ".verdict/packs/<slug>"},
		[]string{"schemas/pack.schema.json"})
	assertHintFragments(t, VerbRefusalHint("pack", &RefusalError{Code: "bad-pack", ReservedNamespace: true}),
		"pack verb reserved bad-pack", []string{"rename the pack"}, []string{"schemas/pack.schema.json"})
	plain := RefusalHint(&RefusalError{Code: "bad-pack"})
	assertHintFragments(t, plain, "plain bad-pack", []string{"schemas/pack.schema.json"}, []string{"rename"})
}

// TestHintForDrainIncomplete names the command that retries only the replies
// that did not land: the ledger makes the already posted ones no-ops.
func TestHintForDrainIncomplete(t *testing.T) {
	assertHintFragments(t, HintFor("drain-incomplete"), "drain-incomplete",
		[]string{"drain --post", "ledger skips replies already posted"}, nil)
}

// TestHintForPostSecretShaped proves the refusal's hint offers both ways out —
// strip the value from either draft, or publish it on purpose — without naming
// a file that only one verb writes, or anything that could be the value itself.
func TestHintForPostSecretShaped(t *testing.T) {
	assertHintFragments(t, HintFor("post-secret-shaped"), "post-secret-shaped",
		[]string{"remove the value from the draft", "--allow-secret-values"},
		[]string{"AKIA", "ghp_", "sk-ant"})
}

// TestHintForBlockedResumeDropsTheSameCommand proves a canceled run whose
// bundle cannot resume gets a hint it can follow: the message above it says
// `--resume` cannot continue the execution, so the hint may not advertise the
// command as typed. A cancel that can resume keeps the generic line, which
// its `re-enter:` command completes with `--resume`.
func TestHintForBlockedResumeDropsTheSameCommand(t *testing.T) {
	blocked := VerbRefusalHint("run", &RefusalError{Code: "canceled", ResumeBlocked: true})
	for _, want := range []string{"without --resume", "then re-run"} {
		if !strings.Contains(blocked, want) {
			t.Errorf("blocked-resume hint = %q, want %q", blocked, want)
		}
	}
	if strings.Contains(blocked, "the same command") {
		t.Errorf("blocked-resume hint = %q, must not name the command the refusal rejects", blocked)
	}
	const generic = "try: address the cause above, then re-run the same command"
	if got := VerbRefusalHint("run", &RefusalError{Code: "canceled"}); got != generic {
		t.Errorf("resumable cancel hint = %q, want %q", got, generic)
	}
}

// TestBadRootHintNamesTheRunningVerb proves the bad-root try line names the
// verb the operator ran for dashboard, acp, and lsp, each of which shares
// serve's root refusal but not its name.
func TestBadRootHintNamesTheRunningVerb(t *testing.T) {
	for _, verb := range []string{"dashboard", "acp", "lsp"} {
		t.Run(verb, func(t *testing.T) {
			want := "try: pass --root <existing-directory>, or run " + verb + " inside a checkout"
			if got := VerbRefusalHint(verb, &RefusalError{Code: "bad-root"}); got != want {
				t.Errorf("bad-root hint for %s = %q, want %q", verb, got, want)
			}
		})
	}
}

// assertHintFragments proves the hint contains every required fragment and
// none of the forbidden ones.
func assertHintFragments(t *testing.T, hint, code string, want, deny []string) {
	t.Helper()
	for _, frag := range want {
		if !strings.Contains(hint, frag) {
			t.Errorf("HintFor(%q) = %q, want %q", code, hint, frag)
		}
	}
	for _, frag := range deny {
		if strings.Contains(hint, frag) {
			t.Errorf("HintFor(%q) = %q, must not name %q", code, hint, frag)
		}
	}
}

// TestHintGoldenPinsEveryRefusalCode walks the registry and pins what each
// code resolves to: an exact row, an open family, or the generic fallback,
// then each verb's own line where it replaces that row.
// Deleting a row — `bad-since` included, whose family would otherwise absorb
// it — moves the golden instead of silently degrading the operator's hint.
func TestHintGoldenPinsEveryRefusalCode(t *testing.T) {
	codes := RefusalCodes()
	if len(codes) == 0 {
		t.Fatal("RefusalCodes returned nothing; the golden would pin no code")
	}
	var sb strings.Builder
	for _, code := range codes {
		sb.WriteString(code + "\t" + HintFor(code) + "\n")
		for _, verb := range []string{"backtest", "demo", "drain", "loop", "lsp", "run"} {
			if hint := ruleFor(code).own(verb); hint != "" {
				sb.WriteString(code + " (" + verb + ")\t" + hint + "\n")
			}
		}
	}
	golden.Check(t, "hints", sb.String())
}

// TestHintForUnknownCodeIsTheFallback proves a code outside the table and
// outside every prefix family still gets the generic remediation line.
func TestHintForUnknownCodeIsTheFallback(t *testing.T) {
	const fallback = "try: address the cause above, then re-run the same command"
	for _, code := range []string{"not-a-real-code", "zzz-nothing"} {
		if got := HintFor(code); got != fallback {
			t.Errorf("HintFor(%q) = %q, want the fallback", code, got)
		}
	}
}
