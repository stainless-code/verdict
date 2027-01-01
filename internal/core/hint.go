package core

import (
	"fmt"
	"slices"
	"strings"
)

// HintRule pairs a refusal-code matcher with its remediation hint.
type HintRule struct {
	prefix string
	hint   string
	verbs  *verbLines
	codes  []string
}

// The sandbox messages link a page of their own: GitHub shows no file as large
// as the manual, so no link into it opens.
const (
	sandboxLimitsURL = "https://github.com/stainless-code/verdict/blob/main/docs/sandbox-limits.md"
	// ProcessEnvironmentsURL says why macOS cannot hide them and what helps.
	ProcessEnvironmentsURL = sandboxLimitsURL + "#macos-other-processes-environments"
	// NetworkOnlyURL says what a sandbox that only removes the network shows.
	NetworkOnlyURL = sandboxLimitsURL + "#linux-a-sandbox-that-only-removes-the-network"
	// CICostURL says how to limit what reviews cost on a CI runner.
	CICostURL = "https://github.com/stainless-code/verdict/blob/main/docs/ci-recipe.md#limit-what-reviews-cost"
	// RunnerSandboxURL says what a review on a CI runner needs.
	RunnerSandboxURL = sandboxLimitsURL + "#linux-what-a-review-on-a-ci-runner-needs"
)

type verbLines struct {
	backtest string
	demo     string
	drain    string
	loop     string
	lsp      string
	report   string
	run      string
}

const (
	demoRerunHint = "try: re-run for a fresh bundle, or with another agent (--agent <name>) " +
		"if this one repeats the problem named above; --keep keeps the bundle to inspect"
	shippedAgentHint = "try: put the real agent CLI first on PATH (this verb launches only the " +
		"built-in agent table), or pass --agent for the one you meant"
	raiseBudgetHint     = "try: raise REVIEW_BUDGET_USD or the budget_usd default, whichever the message names, then start again"
	raiseAndStartHint   = "try: raise the limit where the message says, then start again"
	replayLimitHint     = "try: do what the message says: it names the limit to raise, or when to start again"
	knownAndStartHint   = "try: turn off spend.require_known_estimate in the settings file that the message names, then start again"
	noOptOutSandboxHint = "try: on Linux install bubblewrap and allow unprivileged user namespaces, " +
		"or pass --agent for one verified there"
)

var hintRules = []HintRule{
	{codes: []string{"ignore-too-large"}, hint: "try: keep .verdict/ignore under 64 KiB and 1,000 patterns, then re-fetch"},
	{codes: []string{"bad-min-severity"}, hint: "try: pass critical|important|informational|off"},
	{codes: []string{"bad-ignore"}, hint: "try: use one glob per line, # comments and ! to re-include, then re-fetch"},
	{codes: []string{"extension-unlisted"}, hint: "try: add the extension to extensions in your settings file " +
		"with its absolute path and sha256 (docs/extensions.md), then re-run"},
	{codes: []string{"extension-invalid"}, hint: "try: point the entry at an executable file outside the reviewed " +
		"checkout that only you can replace, then re-run"},
	{codes: []string{"extension-digest-mismatch"}, hint: "try: read the program you now have, and record its new " +
		"sha256 only if you trust it"},
	{codes: []string{"extension-sandbox-unavailable"}, hint: "try: fix what the message names; on Linux install " +
		"bubblewrap and allow unprivileged user namespaces; extensions run on Linux and macOS only"},
	{codes: []string{"extension-failed"}, hint: "try: check the extension's own requirements (verdict extension " +
		"test <name>), then re-run, or drop --evidence"},
	{codes: []string{"extension-bad-output"}, hint: "try: report it to the extension's author with the output of " +
		"verdict extension test <name>, or drop --evidence"},
	{codes: []string{"extension-protocol-mismatch"}, hint: "try: install the extension release that speaks this " +
		"verdict's protocol version and matches the settings entry"},
	{codes: []string{"extension-limit"}, hint: "try: raise timeout_seconds, cpu_seconds or memory_mib on the entry, " +
		"or review a smaller change; output caps are fixed"},
	{codes: []string{"extension-content-unavailable"}, hint: "try: run inside a clone that holds the reviewed " +
		"commit (git fetch), then re-run"},
	{codes: []string{"extension-nonconformant"}, hint: "try: fix the failed cases above (docs/extensions.md), then " +
		"re-run verdict extension test"},
	{codes: []string{"missing-fix-patch"}, hint: "try: run verdict fix on this bundle; each pass writes fix.patch"},
	{codes: []string{"patch-stale"}, hint: "try: save or restore the named files to the patch's base, " +
		"or run verdict fix again for a patch of the current tree"},
	{codes: []string{"patch-unsafe"}, hint: "try: read fix.patch and apply it by hand with git apply if you trust it"},
	{codes: []string{"finding-unconfirmed"}, hint: "try: accept the finding first (verdict triage --status addressed), " +
		"then promote it"},
	{codes: []string{"bad-suppression"}, hint: "try: give each suppression a path, source, " +
		"reason (30+ characters for agent) and matching exclusion_id"},
	{
		codes: []string{"read-only-tool"}, hint: "try: restart the MCP server without --read-only",
		verbs: &verbLines{lsp: "try: restart verdict lsp without --read-only"},
	},
	{codes: []string{"panel-empty"}, hint: "try: configure defaults.panel with a synthesizer and verifiers, re-fetch, then re-run panel"},
	{codes: []string{"panel-too-large"}, hint: "try: narrow the review or roster (100 findings, 4 verifiers maximum), then re-run panel"},
	{
		codes: []string{"bad-panel"}, hint: "try: fix verification/verdicts.json: " +
			"one result per (sig, model), a known verdict, evidence 10–500 characters",
		verbs: &verbLines{
			demo: demoRerunHint,
		},
	},
	{
		codes: []string{"panel-stale"}, hint: "try: re-run verification/dispatch.md against the current " +
			"bundle head and rewrite verification/verdicts.json",
		verbs: &verbLines{
			demo: demoRerunHint,
		},
	},
	{codes: []string{"auth-missing"}, hint: "try: export the credential named above, then re-run"},
	{codes: []string{"context-invalid"}, hint: "try: check each --context path (relative paths resolve against " +
		"the current directory), then re-run"},
	{codes: []string{"issue-invalid"}, hint: "try: pass --issue owner/repo#12, #12, or a GitHub issue URL, " +
		"then re-run"},
	{codes: []string{"spec-too-large"}, hint: "try: narrow the --spec file under 150 checklist items or split the PR, then re-fetch"},
	{
		codes: []string{"fetch-failed"},
		hint:  "try: run 'gh auth status', confirm the repo/PR spelling, then re-run",
	},
	{
		codes: []string{"pr-read-failed", "threads-failed"},
		hint:  "try: run 'gh auth status' (GitHub) or 'glab auth status' (GitLab), confirm the repo/PR spelling, then re-run",
	},
	{codes: []string{"drafts-invalid"}, hint: "try: fix the named site in drain.replies.json, then re-run drain --agent"},
	{codes: []string{"drafts-stale"}, hint: "try: re-run drain for a fresh plan, then draft against its new plan_digest"},
	{codes: []string{"drain-failed"}, hint: "try: refresh threads, confirm host auth, then re-run drain"},
	{codes: []string{"drain-incomplete"}, hint: "try: re-run the same drain --post command; the ledger skips replies already posted"},
	{codes: []string{"prompt-dump-failed"}, hint: "try: reinstall verdict; an embedded Procedure file is missing"},
	{codes: []string{"post-content-changed"}, hint: "try: re-run the preview to see the review as it is now, then submit again"},
	{codes: []string{"post-failed"}, hint: "try: narrow anchor drift or body size (see above), then re-run"},
	{codes: []string{"post-timeout"}, hint: "try: check the pull request for the review, " +
		"then re-run the preview and submit again only if it is absent"},
	{
		codes: []string{"post-secret-shaped"}, hint: "try: remove the value from the draft and re-run; " +
			"post can pass --allow-secret-values to publish it anyway",
		verbs: &verbLines{
			drain: "try: remove the value from drain.replies.json " +
				"(rotate it if it was real), then re-run drain --post",
		},
	},
	{codes: []string{"fix-patch-secret"}, hint: "try: remove the value from the worktree (rotate it " +
		"if it was real), then re-run fix"},
	{codes: []string{"fixtures-failed"}, hint: "try: make .verdict writable, then re-run backtest fixtures"},
	{codes: []string{"fixtures-invalid"}, hint: "try: check the --fixture id against the catalog, " +
		"or repair bench/quality/fixtures.json, then re-run"},
	{codes: []string{"fixtures-recording-invalid"}, hint: "try: fix the named recording, then re-run backtest fixtures"},
	{codes: []string{"filtered-out"}, hint: "try: remove --filter to review every PR, or change the trigger at the PR base and re-fetch"},
	{codes: []string{"trigger-failed"}, hint: "try: re-fetch the bundle so its base-snapshot policy is complete, then re-run"},
	{
		codes: []string{"diff-too-large"},
		hint:  "try: split the range (--range/--base/--base-sha) or narrow with a paths filter, then re-fetch",
		verbs: &verbLines{
			demo: "try: review a smaller change, or raise REVIEW_MAX_BYTES for a deliberate exception; " +
				"to review a range, use fetch or fetch-local instead of demo",
		},
	},
	{
		codes: []string{"upstream-diff-too-large"}, hint: "try: re-fetch narrowed to a range via --base-sha/--since, " +
			"or narrow with a paths filter, then re-run",
		verbs: &verbLines{
			demo: "try: pick a smaller pull request; to review part of this one, " +
				"fetch a range of it with verdict fetch instead of demo",
		},
	},
	{
		codes: []string{"missing-chunk-coverage", "missing-chunk-snapshot"}, hint: "try: re-fetch the bundle with --chunk, " +
			"then re-synthesize across all chunks and re-run",
		verbs: &verbLines{
			demo: demoRerunHint,
		},
	},
	{codes: []string{"html-not-export"}, hint: "try: choose a new, empty, or previous HTML export directory"},
	{codes: []string{"html-symlink"}, hint: "try: choose an HTML export directory that is not a symlink"},
	{codes: []string{"missing-index"}, hint: "try: run 'verdict index build' first"},
	{codes: []string{"missing-sarif"}, hint: "try: pass an existing SARIF 2.1.0 file with --from sarif <file|->"},
	{codes: []string{"bad-from"}, hint: "try: name a supported source (ingest: sarif; adopt: a local bundle slug)"},
	{codes: []string{"bad-glob"}, hint: "try: pass a portable repository-relative glob (no .., no absolute path, no backslash)"},
	{codes: []string{"bad-sarif"}, hint: "try: pass a valid UTF-8 SARIF 2.1.0 JSON file with repository-relative URIs"},
	{codes: []string{"sarif-too-large"}, hint: "try: split or trim the SARIF report under 8 MiB before ingesting"},
	{codes: []string{"ingest-failed"}, hint: "try: confirm the bundle path and SARIF file readability, then re-run"},
	{
		codes: []string{"bad-compare"},
		hint: "try: pass a different non-empty baseline (--compare <bundle-dir|pr|local-name>): not the " +
			"bundle being reported, and not one from another repository or review host",
	},
	{
		codes: []string{"missing-compare-bundle"},
		hint:  "try: pass an existing bundle directory, or the PR or local-<name> the prior run left under .verdict/state",
	},
	{
		codes: []string{"unsafe-compare-bundle"},
		hint:  "try: pass the bundle directory itself, not a symlink, a file, or a device",
	},
	{
		codes: []string{"corrupt-compare-bundle"},
		hint:  "try: re-run record or post on the baseline bundle, or restore its findings.json from backup, then re-run",
	},
	{
		codes: []string{"unrecorded-compare-bundle"},
		hint:  "try: record or post the baseline bundle first, then re-run report --compare",
	},
	{codes: []string{"missing-sig"}, hint: "try: pass the sig of one finding as --sig <sig>; " +
		"verdict report lists every finding of this review with its sig"},
	{codes: []string{"missing-patch"}, hint: "try: write {\"verifyCmd\": \"<the command that proves the fix>\"} " +
		"to the file named above, then re-run"},
	{codes: []string{"missing-review-file"}, hint: "try: let 'verdict run' write the review, or write the file named " +
		"above yourself, then re-run"},
	{prefix: "missing-", hint: "try: run the fetch/record step named above first, then re-run"},
	{
		codes: []string{"no-selected-findings"},
		hint: "try: re-fetch the PR for current reactions, widen --min-severity/--paths, " +
			"or triage the selected sigs, then re-run",
	},
	{
		codes: []string{"no-verify-history"},
		hint:  "try: run verdict verify on the bundle once, then verify --rerun",
	},
	{
		codes: []string{"posture-broader"},
		hint: "try: add the sandbox flag the message names, drop extra --env-allowlist names or remove " +
			"the setting it names, or run verdict verify to record a new run",
	},
	{
		codes: []string{"no-verify-cmd"},
		hint: "try: write verifyCmd in the bundle's patch.json (the command verify and " +
			"fix --all hand back), or pass --verify-cmd <cmd> to a fix batch, then re-run",
	},
	{
		codes: []string{
			"not-a-repo", "not-local", "no-pr-target", "no-threads", "report-failed",
			"config-no-bundle",
		},
		hint: "try: run the fetch/record step named above first, then re-run",
	},
	{
		codes: []string{"corrupt-store"},
		hint: "try: restore the file or directory the message names from backup (permissions included), " +
			"or move it aside and rebuild the store, then re-run",
	},
	{
		codes: []string{"bad-params"},
		hint: "try: send one of the commands initialize advertised in executeCommandProvider.commands " +
			"(a --read-only server lists no write command)",
	},
	{
		codes: []string{"dashboard-no-tty"},
		hint:  "try: run verdict dashboard in a terminal, or pass --once for a single plain-text frame",
	},
	{
		codes: []string{"dashboard-no-vt"},
		hint:  "try: run verdict dashboard in Windows Terminal or Windows 10+ conhost, or pass --once for a single plain-text frame",
	},
	{
		codes: []string{codeBadRoot},
		hint:  "try: pass --root <existing-directory>, or run serve inside a checkout",
		verbs: &verbLines{
			report: "try: pass --root <existing-directory>, or run report inside a checkout",
		},
	},
	{
		codes: []string{"bundle-ambiguous"},
		hint: "try: address the local bundle as local-<name>; the bare name resolves to a different " +
			"directory than the discovered one",
	},
	{
		codes: []string{"bundle-outdated"},
		hint: "try: re-create the bundle with this verdict — re-fetch a review bundle (verdict fetch, " +
			"or verdict fetch-local), re-run the review and record, re-run a benchmark bundle — then re-run",
	},
	{
		codes: []string{"bundle-unreadable"},
		hint: "try: make every bundle file a regular, readable file (a FIFO or device cannot be " +
			"fingerprinted), then re-run the preview",
	},
	{
		codes: []string{"serve-listen-failed"},
		hint:  "try: pass --port 0 for a kernel-assigned port, or free the named address, then re-run",
	},
	{codes: []string{"skill-no-detected-agent"}, hint: "try: name the agent explicitly with " +
		"'verdict skill install --agent <name>'"},
	{codes: []string{"skill-path-not-inventory"}, hint: "try: run 'verdict skill files' to list every embedded path"},
	{codes: []string{"skill-not-installed"}, hint: "try: install first with " +
		"'verdict skill install --dir <skills-dir>', or check the target"},
	{codes: []string{"bad-timeout"}, hint: "try: pass --timeout <positive-seconds> (default 300)"},
	{
		codes: []string{"bad-target-url"}, hint: "try: paste the plain pull request URL " +
			"(https://github.com/<owner>/<repo>/pull/<number>), or pass <owner/repo> <pr> --provider <name>",
		verbs: &verbLines{
			loop: "try: pass <owner/repo>, or paste a plain pull request URL to name the repository",
			run: "try: paste the plain pull request URL (https://github.com/<owner>/<repo>/pull/<number>), " +
				"or pass <owner/repo> <pr|local-name> for a fetched bundle",
		},
	},
	{
		codes: []string{"target-unresolved"}, hint: "try: pass the target explicitly as <owner/repo> <pr>, or a pull request URL",
		verbs: &verbLines{
			loop: "try: pass the target explicitly as <owner/repo>, or a pull request URL",
		},
	},
	{codes: []string{"host-mismatch"}, hint: "try: point the target, the bundle, and the host variable named above " +
		"at one host, then re-run"},
	{codes: []string{"bad-approve"}, hint: "try: pass --approve=true|false"},
	{
		codes: []string{"bad-review-schema"}, hint: "try: set \"schema_version\": \"1\" in review.json",
		verbs: &verbLines{
			demo: demoRerunHint,
		},
	},
	{codes: []string{"bad-rigor-policy"}, hint: "try: pass --require-rigor <tier>=<said|pointed|walked|ran|reproduced>, " +
		"or fix rigor_policy in the trusted-base .verdict/config.json"},
	{
		codes: []string{"bad-validation"}, hint: "try: fix validation.json to match " +
			"schemas/validation.schema.json — a 10-500 character reason, one result per finding sig",
		verbs: &verbLines{
			demo: demoRerunHint,
		},
	},
	{
		codes: []string{"validation-stale"}, hint: "try: re-run the validation pass against the current head, " +
			"or delete validation.json to post unreviewed",
		verbs: &verbLines{
			demo: demoRerunHint,
		},
	},
	{codes: []string{"rigor-below-floor"}, hint: "try: deepen the evidence for the named findings, " +
		"or re-run with --force to publish them and record the bypass"},
	{codes: []string{"approve-blocked"}, hint: "try: clear what the message names, or re-run with --force"},
	{
		codes: []string{"budget-exceeded"}, hint: "try: re-run with --consent-over-budget once the spend " +
			"is approved, or raise REVIEW_BUDGET_USD/the typed budget_usd default",
		verbs: &verbLines{
			backtest: raiseBudgetHint, demo: raiseBudgetHint, loop: raiseBudgetHint,
			drain: "try: raise REVIEW_BUDGET_USD or the budget_usd default, then fetch again and re-run drain",
		},
	},
	{codes: []string{"spend-unreadable"}, hint: "try: apply the fix the message gives for " +
		"each file it names, then re-run — no consent flag lifts this"},
	{
		codes: []string{"spend-capped"}, hint: "try: re-run with --consent-over-budget once the spend is approved, " +
			"or raise the ceiling the message names: the personal spend ceiling (spend.budget_usd in the operator settings) " +
			"or the monthly ceiling (monthly_budget_usd). Then fetch again; a ceiling in the repository's .verdict/config.json " +
			"counts only once it is on the base branch",
		verbs: &verbLines{
			backtest: replayLimitHint, demo: raiseAndStartHint, loop: raiseAndStartHint,
			drain: "try: raise the limit where the message says, then fetch again and re-run drain",
		},
	},
	{codes: []string{"run-cost-limit"}, hint: "try: run again with a higher --max-cost-usd, or, where the message offers " +
		"it, with --resume, which keeps the reviewers that finished"},
	{
		codes: []string{"budget-unknown"}, hint: "try: re-run with --consent-over-budget, or turn off " +
			"spend.require_known_estimate in the settings file that the message names, and fetch again",
		verbs: &verbLines{
			backtest: knownAndStartHint, demo: knownAndStartHint, loop: knownAndStartHint,
			drain: "try: turn off spend.require_known_estimate in the settings file that the message names, " +
				"then fetch again and re-run drain",
		},
	},
	{codes: []string{"bad-usage"}, hint: "try: fix the usage record named above to match " +
		"schemas/usage.schema.json, then re-run"},
	{codes: []string{"duplicate-payload"}, hint: "try: re-run with --force to repost the identical payload — " +
		"re-fetch if the earlier review was deleted"},
	{codes: []string{"already-reviewed-patch"}, hint: "try: re-run with --force to post the same change again, " +
		"or fetch the delta/base for a new review"},
	{codes: []string{"no-open-findings"}, hint: "try: lower --min-severity, widen --paths, or read the bundle with report"},
	{codes: []string{"no-patch-match"}, hint: "try: pass --from <local-slug>, or re-fetch the target bundle " +
		"so identity.json exists"},
	{codes: []string{"ambiguous-patch-match"}, hint: "try: pass the exact --from <local-slug> named above"},
	{codes: []string{"already-posted"}, hint: "try: re-run with --force to override, or fetch --base-sha " +
		"<posted-head> for the delta and review it instead — re-fetch if the earlier review was deleted"},
	{codes: []string{"pr-not-open"}, hint: "try: re-fetch the PR (bundle may be stale)"},
	{codes: []string{"unknown-sig", "ambiguous-sig", "unknown-judgment"}, hint: "try: copy the full sig prefix from report output"},
	{codes: []string{"unknown-recipe"}, hint: "try: pass --recipe <name> from the list above; " +
		"recipes live in .verdict/recipes.json at the base, so commit the entry there and re-fetch"},
	{
		codes: []string{"bad-sig"},
		hint:  "try: list open inline sigs with report --status open --kind inline, then re-run with the full prefix",
	},
	{codes: []string{"conflicted-tree"}, hint: "try: resolve the conflicts (or abort the merge), then re-run"},
	{codes: []string{"no-reproduction"}, hint: "try: re-run record with a reproduction block, then re-run fix --test"},
	{codes: []string{"test-conflict"}, hint: "try: resolve the named target or symlink by hand, then re-run fix --test"},
	{codes: []string{"fix-ceiling"}, hint: "try: triage the sig or split the fix — the 3-pass ceiling is hard-coded"},
	{codes: []string{"scope-escape"}, hint: "try: revert or stash files outside the anchor path, then re-run fix"},
	{
		codes: []string{"rationale-required"}, hint: "try: add --rationale with 30+ chars, or --force",
		verbs: &verbLines{lsp: "try: send a rationale of 30+ characters in the command's argument"},
	},
	{codes: []string{codeProviderUnknown}, hint: "try: pass --provider github|gitlab|gitcafe|forgejo|bitbucket|azure"},
	{codes: []string{"already-adopted", "provider-unimplemented"}, hint: "try: use the verb named above for this bundle kind"},
	{codes: []string{"needs-confirm"}, hint: "try: re-run with --yes to add what is missing, " +
		"or with --print to see a newer CI file; neither overwrites anything"},
	{codes: []string{"bad-settings-credentials"}, hint: "try: remove the credential key from the settings file " +
		"(credentials never live there), then re-run"},
	{codes: []string{"bad-settings"}, hint: "try: keep only " +
		strings.Join(SettingsTopKeys(), "/") + " keys (see docs/manual.md), then re-run"},
	{
		codes: []string{"controls-unavailable"}, hint: "try: check out the PR base (actions/checkout fetch-depth: 0, " +
			"or git fetch --depth=1 origin <base>), then re-fetch; fetch --allow-head-controls is the explicit opt-out",
		verbs: &verbLines{
			demo: "try: make the base commit readable in this checkout " +
				"(a full clone, or fetch that commit with git), then re-run",
		},
	},
	{codes: []string{"controls-stale"}, hint: "try: re-fetch the bundle (controls changed under it), then re-run"},
	{codes: []string{"coverage-stale"}, hint: "try: re-run fetch-local, review the new bundle, then record again"},
	{
		codes: []string{"coverage-incomplete"}, hint: "try: stamp review.json " +
			"\"coverage\": [{\"file\": \"...\", \"ranges\": \"1-240\"}] for every changed file, " +
			"or re-run next --coverage to see the gaps, then post again",
		verbs: &verbLines{
			demo: demoRerunHint,
		},
	},
	{codes: []string{"controls-too-large"}, hint: "try: trim the named control file under its cap, commit it at base, then re-fetch"},
	{
		codes: []string{"bad-review-input"}, hint: "try: fix the malformed agent input named above " +
			"(review.json wants findings[]; each finding wants path, line, severity, claim, quote and confidence), then re-run",
		verbs: &verbLines{
			demo: demoRerunHint,
		},
	},
	{
		codes: []string{CodeReviewInsufficient}, hint: "try: fix the evidence gaps named above " +
			"(quote at path:line, receipt hunk key, spec item), rewrite review.json, then re-run record or run --rounds",
		verbs: &verbLines{
			demo: demoRerunHint,
		},
	},
	{codes: []string{"index-capped"}, hint: "try: narrow --from/--at to a smaller tree " +
		"(the 97 MiB git capture cap is fixed; the typed caps cover file, tree and shard bytes only)"},
	{codes: []string{"index-corrupt", "index-failed"}, hint: "try: delete .verdict/index and rebuild with 'verdict index build'"},
	{codes: []string{"bad-since"}, hint: "try: pass --since <90d|12w|18mo|2y|ref> " +
		"(a bare m is not a unit, and the ref must precede --until)"},
	{codes: []string{"bad-until"}, hint: "try: pass --until <ref> that is an ancestor of HEAD"},
	{codes: []string{"bad-pack"}, hint: "try: fix pack.json against schemas/pack.schema.json " +
		"(exact lowercase keys, every id paired with its markdown file), then re-run"},
	{codes: []string{"bad-path"}, hint: "try: pass the path as Git spells it — repository-relative, " +
		"forward slashes, no '..' segment"},
	{codes: []string{"bad-scan"}, hint: "try: pass --scan <path> for a file or directory inside the repository " +
		"(no symlink, and .git/.verdict are never scanned), or narrow --scan so the tree fits the cap"},
	{codes: []string{"bad-pack-source"}, hint: "try: use https://host/path with no userinfo, " +
		"ssh://user@host/path, or user@host:path — a token in the URL, ref, or path is recorded " +
		"in the committed lock; use an ssh key or a public https URL"},
	{codes: []string{"bad-lock-source"}, hint: "try: re-run 'verdict pack add <dir|git-url>' " +
		"from the pack source so .verdict/verdict.lock records a valid source"},
	{codes: []string{"pack-conflict"}, hint: "try: add \"replace\": [\"<lower pack name>\"] " +
		"to the higher pack's manifest, or rename the conflicting id"},
	{codes: []string{"pack-git-failed"}, hint: "try: check the source URL, the ref, " +
		"your access, and the network, then re-run"},
	{codes: []string{"pack-lock-drift"}, hint: "try: re-add the pack with " +
		"'verdict pack add <dir|git-url>' so .verdict/verdict.lock records its current tree hash"},
	{codes: []string{"pack-lock-missing"}, hint: "try: run 'verdict pack add <dir|git-url>' " +
		"to vendor the pack and write its .verdict/verdict.lock entry"},
	{codes: []string{"pack-staging-stale"}, hint: "try: delete the dot-prefixed sibling under " +
		".verdict/packs/ that the message names by hand (its permissions block the sweep), then re-run"},
	{codes: []string{"pack-test-cases"}, hint: "try: add evals/<case>/diff.patch, findings.json, " +
		"and expect.json to the pack, then re-run 'verdict pack test'"},
	{codes: []string{"pack-too-large"}, hint: "try: trim the pack under 64 KiB per file, 1 MiB total, " +
		"256 files, and 64 lenses, then re-run"},
	{codes: []string{"pack-unsafe-path"}, hint: "try: keep every pack path relative with no symlink " +
		"components, then re-run"},
	{codes: []string{"bad-recipe"}, hint: "try: fix the key named above in " +
		".verdict/recipes.json, commit it at the base, then re-fetch"},
	{codes: []string{"bad-by"}, hint: "try: use one of the dimensions named in the message"},
	{codes: []string{"bad-baseline"}, hint: "try: pass exactly one baseline query parameter naming a bundle in the same root"},
	{codes: []string{"bad-adjudication"}, hint: "try: fix the record entry named above, then re-run " +
		"bench/runner -render <report> -adjudication <record>"},
	{
		codes: []string{"bad-range"}, hint: "try: pass commits, branches or tags that this checkout has, as in " +
			"--range <base>..<head> (git log --oneline and git branch -a list them); fetch one that is missing first",
		verbs: &verbLines{
			demo: "try: change a file, or name a public pull request to review",
		},
	},
	{prefix: "bad-", hint: "try: re-run with one of the valid values named above"},
	{codes: []string{"already-learned"}, hint: "try: cite the existing rule id instead of learning it twice"},
	{codes: []string{"verify-destructive"}, hint: "try: rewrite verifyCmd to stay in-repo and " +
		"non-destructive (run the test runner, not rm/mkfs/dd), then re-run"},
	{codes: []string{"verify-networked"}, hint: "try: rewrite verifyCmd without network fetches or " +
		"pipe-to-shell (fetch fixtures first, run offline), then re-run"},
	{codes: []string{"verify-credential-read"}, hint: "try: rewrite verifyCmd without reading credential paths " +
		"or piping env into the network, then re-run"},
	{codes: []string{"verify-repo-escape"}, hint: "try: rewrite verifyCmd with repo-relative paths (/tmp for scratch), then re-run"},
	{codes: []string{"verify-indirection"}, hint: "try: write the tool word plainly instead of " +
		"$VAR, then re-run"},
	{codes: []string{"review-sandbox-unavailable"}, hint: "try: fix what the message names, then re-run; " +
		"verdict doctor checks the sandbox"},
	{codes: []string{"sandbox-unavailable"}, hint: "try: on Linux install bubblewrap and allow unprivileged " +
		"user namespaces; on macOS sandbox-exec ships with the OS — or re-run without --sandbox on a command you trust"},
	{
		codes: []string{"agent-mismatch"}, hint: "try: define it in settings.json agents with an absolute binary path, " +
			"or pass --agent for the one you meant",
		verbs: &verbLines{
			demo:  shippedAgentHint,
			drain: shippedAgentHint,
		},
	},
	{codes: []string{"agent-missing"}, hint: "try: install the agent CLI (or put it on PATH), or re-run with " +
		"--agent <name> for one you have"},
	{codes: []string{"agent-has-shell"}, hint: "try: pass --agent for one that needs no opt-in (the manual's " +
		"Review configuration lists them), or pass --allow-agent-shell to accept " +
		"that a prompt-injected diff can make this one run commands"},
	{codes: []string{"agent-runs-code"}, hint: "try: pass --agent for one that needs no opt-in (the manual's " +
		"Review configuration lists them), or pass --allow-agent-tooling to accept " +
		"that this one may run code from the reviewed tree, or use the MCP servers you set up for it"},
	{codes: []string{"agent-spawn-failed"}, hint: "try: check the binary runs from your shell " +
		"(permissions, shebang), then re-run"},
	{
		codes: []string{"agent-timeout"}, hint: "try: re-run with a larger --timeout, " +
			"or pass the agent's faster flags after '--'",
		verbs: &verbLines{
			demo: "try: re-run with a larger --timeout",
		},
	},
	{
		codes: []string{"agent-failed"}, hint: "try: read the recorded tail in launcher.json " +
			"(under x-finder-N/ when two finders ran): " +
			"fix the invocation (the agent's own flags go after '--') and re-run, " +
			"or if the agent declined the content, re-run with another agent (--agent <name>)",
		verbs: &verbLines{
			demo: "try: read the recorded tail in launcher.json " +
				"(demo keeps the bundle only with --keep): fix what the agent CLI reports and re-run, " +
				"or if the agent declined the content, re-run with another agent (--agent <name>)",
			drain: "try: read the recorded tail in launcher.json: " +
				"fix the invocation (the agent's own flags go after '--') and re-run, " +
				"or if the agent declined the content, re-run with another agent (--agent <name>)",
		},
	},
	{codes: []string{"agent-record-failed"}, hint: "try: make the bundle directory writable " +
		"(or re-fetch the bundle), then re-run"},
	{codes: []string{"cannot-resume"}, hint: "try: re-run without --resume with --finders 2 to " +
		"start a two-finder execution (the interrupted one is retired to x-superseded/), then pass " +
		"the same --finders 2 when you resume that"},
	{codes: []string{"resume-drift"}, hint: "try: re-run without --resume to retire the interrupted " +
		"execution and review the bundle as it stands; --resume only continues unchanged inputs"},
	{codes: []string{"review-unfinished"}, hint: "try: start the review again with 'verdict run' " +
		"and let it end; to write the review yourself instead, delete review.json and " +
		"review.unfinished.json from the bundle first"},
	{codes: []string{"record-stale"}, hint: "try: run 'verdict record <repo> <slug>' again on the " +
		"current review, then post — record.json's decision predates the review or the bundle"},
	{
		codes: []string{"repair-exhausted"}, hint: "try: fix every error named in error.problems, " +
			"then re-run (check the round files)",
		verbs: &verbLines{
			demo: demoRerunHint,
		},
	},
	{codes: []string{"artifact-path-unsafe"}, hint: "try: remove the named symlink from the bundle " +
		"(verdict owns that path as a plain file), then re-run"},
	{codes: []string{"rounds-path-unsafe"}, hint: "try: remove the named path from the bundle " +
		"(verdict owns it as a plain directory), then re-run"},
	{codes: []string{"seed-path-unsafe"}, hint: "try: apply the fix the message gives for " +
		"the path it names, then re-run"},
	{
		codes: []string{"no-review-artifact"}, hint: "try: add --finders 1 --print to that run " +
			"and start the command it prints yourself, to see why no review.json appeared: fix the invocation and re-run, " +
			"or if the agent declined the content, re-run with another agent (--agent <name>)",
		verbs: &verbLines{
			demo: "try: read the recorded tail in launcher.json " +
				"(demo keeps the bundle only with --keep) to see why no review.json appeared: " +
				"fix what the agent CLI reports and re-run, " +
				"or if the agent declined the content, re-run with another agent (--agent <name>)",
			drain: "try: read the recorded tail in launcher.json " +
				"to see why no usable drain.replies.json appeared: " +
				"fix the invocation (the agent's own flags go after '--') and re-run, " +
				"or if the agent declined the content, re-run with another agent (--agent <name>)",
		},
	},
	{
		codes: []string{"stale-review-artifact"}, hint: "try: delete the stale review.json " +
			"(or let the agent overwrite it), then re-run",
		verbs: &verbLines{
			demo: demoRerunHint,
			drain: "try: delete the stale drain.replies.json " +
				"(or let the agent overwrite it), then re-run",
		},
	},
	{codes: []string{"store-busy"}, hint: "try: wait for the write holding the store's lock " +
		"(the OS drops the lock when its holder exits, so a retry after a crash succeeds), then re-run"},
	{codes: []string{"ledger-too-large"}, hint: "try: trim or archive rows in " +
		".verdict/incidents.jsonl, then re-run"},
	{codes: []string{"unknown-agent"}, hint: "try: re-run with one of the known agent names listed above"},
	{codes: []string{"id-taken"}, hint: "try: pass a different --id"},
	{codes: []string{"cost-panel-unresolved"}, hint: "try: pass the panel that ran, in order: " +
		"--cost-names=<lead>,<lens-1>,<lens-2>"},
	{codes: []string{"cost-models-not-array"}, hint: "try: rewrite models as an array of named entries, then re-run"},
	{codes: []string{"cost-entry-contradicts-panel"}, hint: "try: pass the panel in the order it ran " +
		"(synthesizer first), or fix the entry's name, then re-run"},
	{codes: []string{"cost-entry-unnamed"}, hint: "try: pass every model that ran: --cost-names=<lead>,<lens-1>,<lens-2>"},
	{codes: []string{"cost-unreadable"}, hint: "try: fix or delete the cost record named above, then re-run"},
	{codes: []string{"unknown-rule"}, hint: "try: list rules with learn --status, then re-run"},
	{codes: []string{"already-retired", "not-retired"}, hint: "try: check the rule status with learn --status, then re-run"},
	{codes: []string{"mcp-config-unparseable"}, hint: "try: fix the JSON/TOML syntax (or move the file aside), then re-run"},
	{codes: []string{"mcp-config-foreign", "mcp-config-unmergeable"}, hint: "try: remove the existing MCP entry by hand, then re-run"},
	{codes: []string{"mcp-config-no-home"}, hint: "try: set HOME (or CODEX_HOME), then re-run"},
	{prefix: "mcp-config-", hint: "try: check the config path and permissions named above, then re-run"},
	{codes: []string{"run-mismatch"}, hint: "try: pick another --run, or delete the existing run directory"},
	{codes: []string{"backtest-failed"}, hint: "try: confirm git works in this checkout, then re-run"},
	{codes: []string{"backtest-row-stale"}, hint: "try: delete the named prs/<NNN>/ directory, " +
		"then replay the run so it records a fresh row"},
	{codes: []string{"backtest-run-stale"}, hint: "try: re-mine the run in place with the same " +
		"--run and window, then replay it again"},
	{codes: []string{"window-too-large"}, hint: "try: narrow --since (a shorter span or a later ref), then re-run"},
	{codes: []string{"partial-clone"}, hint: "try: re-clone without --filter=blob:none, then re-run"},
}

func (r HintRule) matches(code string) bool {
	if r.prefix != "" {
		return strings.HasPrefix(code, r.prefix)
	}
	return slices.Contains(r.codes, code)
}

// ExactRefusalCodes returns every exact refusal code in the hint table,
// sorted and deduplicated.
func ExactRefusalCodes() []string {
	codes := make([]string, 0, len(hintRules))
	for _, rule := range hintRules {
		codes = append(codes, rule.codes...)
	}
	slices.Sort(codes)
	return slices.Compact(codes)
}

const hintGapUnlisted = "try: address the gap the message above names, then re-run"

const hintReviewersUnfinished = "try: run the re-enter line below: it starts only what is still to do. " +
	"What each agent said is in launcher.json under x-finder-N/; if one keeps failing, pass another with --agent <name>"

const hintResumeOffered = "try: finish it with the same 'verdict run' command plus --resume, then re-run"

const hintRunAgain = "try: start the review again with 'verdict run', without --resume, then re-run"

const hintSliceOffered = "try: re-fetch with chunking on (--chunk, or the typed chunk default) " +
	"to review the file as line-range slices"

const hintResumeBlocked = "try: address the cause above, then re-run without --resume to start a fresh execution"

const hintRestoreInput = "try: restore the input a resume reads (%s), then re-run with --resume"

const hintAgentUsageLimit = "try: the agent hit its usage limit — wait for the reset or re-run with another agent"

const hintJobObject = "try: Windows would not set up the job object that ends the agent's process tree " +
	"(Win32 error %d) — run verdict where job objects are allowed (outside a restrictive sandbox or security policy), then re-run"

const hintPatchApplied = "try: nothing to apply: every file in fix.patch already holds the patched content"

const hintReviewRunning = "try: wait until the review that is running has ended. If it was killed, start it again " +
	"with 'verdict run'; to write the review yourself instead, delete review.json and review.unfinished.json from the bundle first"

const hintCostUnknown = "try: run again; if the agent leaves out its cost once more, run without --max-cost-usd " +
	"and bound the run with --timeout and --rounds — a higher limit does not help"

const hintReservedNamespace = "try: rename the pack in pack.json into your own namespace " +
	"(for example acme/go), because verdict/ is reserved for built-in packs; if it is already vendored, " +
	"first delete its verdict.lock entry and its .verdict/packs/<slug> tree, then add or sync it again"

const hintSnapshotTimeout = "try: check the repository and worktree for a stuck Git process, lock files, or large LFS/filter operations"

const hintNoCommit = "try: make a first commit, change something, then re-run"

// NoCommitRefusal says that a review has nothing to compare with, because the
// repository holds no commit. The code stays the one the caller refuses with.
func NoCommitRefusal(code string) *RefusalError {
	return &RefusalError{
		Code: code, NoCommit: true,
		Message: "this repository has no commit yet, and a review compares your change with a commit",
	}
}

const hintChunksMissing = `try: stamp review.json "chunks": ["chunk-01", ...] with every chunk you read; ` +
	"chunks/manifest.json names them, and coverage[] does not count here; then re-run"

// A change can bring about this refusal, so the line never offers the way
// without the sandbox.
const hintSecretsUnhidden = "try: review this change in a fresh clone without your secret files in it, or in CI"

// RefusalHint returns the remediation hint for one refusal.
func RefusalHint(ref *RefusalError) string {
	switch {
	case ref.RestoreInput != "":
		return fmt.Sprintf(hintRestoreInput, ref.RestoreInput)
	case ref.ResumeBlocked:
		return hintResumeBlocked
	case ref.AgentUsageLimited:
		return hintAgentUsageLimit
	case ref.SnapshotTimedOut:
		return hintSnapshotTimeout
	case ref.JobObjectCode != 0:
		return fmt.Sprintf(hintJobObject, ref.JobObjectCode)
	case ref.SliceOffered:
		return hintSliceOffered
	case ref.PatchApplied:
		return hintPatchApplied
	case ref.ReservedNamespace:
		return hintReservedNamespace
	case ref.CostUnknown:
		return hintCostUnknown
	}
	return contentHint(ref)
}

// contentHint is about what the repository or the review lacks.
func contentHint(ref *RefusalError) string {
	switch {
	case ref.NoCommit:
		return hintNoCommit
	case ref.ResumeOffered:
		return hintResumeOffered
	case ref.RunAgain:
		return hintRunAgain
	case ref.ReviewRunning:
		return hintReviewRunning
	case ref.ChunksMissing:
		return hintChunksMissing
	case ref.SecretsUnhidden:
		return hintSecretsUnhidden
	case ref.SandboxMissing:
		return noOptOutSandboxHint + "; --allow-unsandboxed-review runs a PR you trust without the sandbox"
	case ref.ReviewersUnfinished:
		return hintReviewersUnfinished
	case ref.Code == CodeReviewInsufficient && len(ref.Problems) == 0:
		return hintGapUnlisted
	}
	return HintFor(ref.Code)
}

// VerbRefusalHint is [RefusalHint] as the operator of verb can follow it.
func VerbRefusalHint(verb string, ref *RefusalError) string {
	hint := RefusalHint(ref)
	if line, ok := verbSpecialHint(verb, ref, hint); ok {
		return line
	}
	if ref.AgentUsageLimited || ref.SnapshotTimedOut || ref.RestoreInput != "" {
		return hint
	}
	if own := ruleFor(ref.Code).own(verb); own != "" && hint != hintGapUnlisted {
		return own
	}
	if line, ok := verbRemedyHint(verb, ref.Code); ok {
		return line
	}
	return hint
}

const (
	codeBadRoot = "bad-root"
	verbDemo    = "demo"
	verbDrain   = "drain"
	verbLoop    = "loop"
)

func verbSpecialHint(verb string, ref *RefusalError, hint string) (string, bool) {
	switch verb {
	case "run", verbDemo, verbDrain, verbLoop:
	default:
		return "", false
	}
	switch {
	case ref.AgentUsageLimited:
		return hint + " (--agent <name>)", true
	case ref.SandboxMissing && (verb == verbDemo || verb == verbDrain):
		return noOptOutSandboxHint, true
	case ref.SnapshotTimedOut:
		return hint + ". Raise --timeout if the repository legitimately takes longer to snapshot", true
	}
	return "", false
}

var providerHintVerbs = map[string]bool{"fetch": true, "threads": true, verbDrain: true, "pr-wait": true, "doctor": true}

var repoOnlyHintVerbs = map[string]bool{verbLoop: true, "trend": true, "risk": true}

func verbRemedyHint(verb, code string) (string, bool) {
	if providerHintVerbs[verb] {
		return "", false
	}
	switch code {
	case codeBadRoot:
		return badRootHint(verb)
	case CodeBadTargetURL:
		return badTargetHint(verb), true
	case CodeTargetUnresolved:
		if repoOnlyHintVerbs[verb] {
			return "try: pass the target explicitly as <owner/repo>, or a pull request URL", true
		}
	}
	return "", false
}

func badRootHint(verb string) (string, bool) {
	switch verb {
	case "dashboard", "acp", "lsp":
		return "try: pass --root <existing-directory>, or run " + verb + " inside a checkout", true
	}
	return "", false
}

func badTargetHint(verb string) string {
	if repoOnlyHintVerbs[verb] {
		return "try: pass <owner/repo>, or paste a plain pull request URL to name the repository"
	}
	return "try: paste the plain pull request URL " +
		"(https://github.com/<owner>/<repo>/pull/<number>), or pass <owner/repo> <pr>"
}

// HintFor returns the remediation hint for a refusal code.
func HintFor(code string) string {
	if hint := ruleFor(code).hint; hint != "" {
		return hint
	}
	return "try: address the cause above, then re-run the same command"
}

func ruleFor(code string) HintRule {
	for _, rule := range hintRules {
		if rule.matches(code) {
			return rule
		}
	}
	return HintRule{}
}

func (r HintRule) own(verb string) string {
	switch {
	case r.verbs == nil:
		return ""
	case verb == "backtest":
		return r.verbs.backtest
	case verb == "demo":
		return r.verbs.demo
	case verb == verbDrain:
		return r.verbs.drain
	case verb == verbLoop:
		return r.verbs.loop
	case verb == "lsp":
		return r.verbs.lsp
	case verb == "report":
		return r.verbs.report
	case verb == "run":
		return r.verbs.run
	}
	return ""
}
