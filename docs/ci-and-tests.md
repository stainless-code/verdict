# CI and test rules

`AGENTS.md` carries the verification ladder. This file carries the rules that
ladder cannot hold, each with the gate behind it and the same marker
vocabulary [`go-rules.md`](go-rules.md) uses: `— enforced:` fails the build
today, `— partly:` means the named gate covers part of the rule, `— review-only:`
means a human reviewer is the only gate.

## Commit messages

- **Never a CI-skip directive in a commit message, not even quoted in a body.**
  The family is `[skip ci]`, `[ci skip]`, and `[no ci]`. — review-only: GitHub
  acts on the token before any job starts, and `release.yml` triggers on the
  `main` push alone (`.github/workflows/release.yml`), so a skip on the merged
  version commit drops every gate on that push _and_ the tag it exists to cut.
  Nothing in `ci.yml` can report it: the run never starts. A push that needs no
  CI says so in the PR body.

## Test determinism

- **A test that can time out while the code is right has a race to fix.** Never
  a larger `-timeout`, never a rerun, never a `t.Skip` to quieten the share. A
  build that goes green on retry is a defect report about the test, and the
  next one is a finding nobody trusts. — partly: `make test-race` runs every
  package once under `-race -shuffle=on` (GO-CONC-07), which surfaces the
  order- and interleaving-dependent class; a widened bound still passes.
- **Poll with `testenv.Until(t, cond)`.** One 15 s bound and one failure shape
  for every wait the test goroutine blocks on, so a child that never reaches
  the awaited state fails the test instead of the suite's global timeout. A
  driver goroutine that must act on either outcome keeps its own loop, because
  `t.Fatalf` cannot run there, and ends it when the call it drives returns,
  never after a count of sleeps. — review-only: a raw `time.Sleep` poll
  compiles and passes.
- **A test that spawns its own `-race` binary starts it under
  `GORACE=atexit_sleep_ms=0`.** The race runtime sleeps a full second before
  every process exits, so each fake-agent launch cost one idle second whatever
  it did (`internal/core/backtest`'s replay suite went from about 175 s to
  about 90 s on that alone). A test that mutates the process environment or
  measures process-wide state (allocations) stays serial; the rest run
  `t.Parallel()`, so a fixture carries its environment and PATH on the request
  instead of `t.Setenv`. — review-only: a missing setting still passes, one
  second slower per spawn.
- **A wait that races a shipped deadline measures the machine.** A fixture whose
  child must start inside a product timeout fails under load while the code is
  right; `internal/readcommon`'s root-probe fixture runs through
  `RepoRootWithBudget` with the test's own budget instead of widening the poll,
  so the shipped 5 s constant stays the product's and never decides the test.
  The signal tests in `cmd/verdict` re-execute the front door, whose child must
  start `git` inside that same probe; they raise it through
  `readcommon.RepoRootBudgetForTest` (the MCP one included: a probe that
  outlasts it refuses the in-flight call with `not-a-repo`, so the verify
  command never runs and the parent's wait ends at 15 s), because a child that
  outlasts it exits before the call the parent waits for.
  The store-lock seam is the same shape: `internal/core/learn`'s eighteen-writer
  test raises `kb.LockWaitForTest` because that queue needs about half a second
  of wait on an idle machine, so the operator's five seconds decided it under
  load. — review-only: nothing detects a fixture that races a constant.
- **A context deadline that runs from the call races the child's start.** A
  context that has ended when `exec.Cmd.Start` runs refuses the spawn with
  `context deadline exceeded` and exit code 0, it does not kill a running
  child, so a 300 ms deadline is spent by any machine that starts `sh` late.
  `TestRunnerCancelDoesNotWaitForPipeHolders` cancels once the child has
  reported its helper instead. — review-only: a short `WithTimeout` around a
  spawn compiles and passes on an idle machine.
- **A fake clock turns a lock budget into a count of polls.** Inside a
  `synctest` bubble the store lock's 5 s wait is 1000 five-millisecond sleeps
  that all run in a few real milliseconds, so a release that lands a few
  milliseconds late spends it. A `Close` alone does that while a fork in the
  same process holds a copy of the descriptor until it execs, which is why
  `storelock` unlocks before it closes. — review-only: nothing detects a
  bubble that waits on a release the kernel delivers late.

## Agent launch (`run --agent`)

- **The launcher is graded end to end, not only by unit tests.**
  `verdict run <repo> <pr|local-name> --agent <name>` defaults to two isolated finders and opposite-finder cross-checks.
  `--finders 1` asserts the original one-process, one-review contract. The unit tests
  drive a scripted commander, so nothing there spawns the shipped argv shape
  against a produced bundle. — enforced: `evals/cases/run-agent.sh`
  (`./evals/one.sh run-agent`), and the CI `evals` lanes re-read
  `evals/results/summary.json` to prove that case `PASS`ed rather than
  trusting the suite to keep running it.

**What it runs.** `make build`, then one case: `./evals/one.sh run-agent`
(`make evals` runs it with the rest). The "agent" is the committed stub
`evals/fixtures/run-agent/agent-stub.sh`, copied onto `PATH` as `claude`, so
the launcher resolves a name out of its own table and the shipped argv shape
is what runs. The stub reads the review path out of the launcher's directive
and writes that one `review.json`. The lane needs no model, no secret, and no
network: a stub `gh` answers first on `PATH`, and the single intercepted call
in the whole case is the PR dry-run's head lookup (the case asserts `run`
itself made zero host calls).

**What it proves.** The default produces four isolated processes when both
finders report a candidate; removing a bound receipt makes approval insufficient.
With `--finders 1`, `--print` renders the exact argv and spawns and writes
nothing. A single-finder launch that writes its file spawns exactly one process in the repository root, hands it
the directive after the operator's pass-through flags, and accepts exactly one
fresh `review.json`; `launcher.json` records the agent, the resolved binary,
the redacted argv (`<prompt>` placeholder, `***REDACTED***` secret operand
while the child still received the real value), timings, exit code, and
freshness. `record` merges the launched review byte-identically, and on a PR
bundle `post --dry-run` accepts the same file at `COMMENT` and writes no
`post.json`. Every failure is typed: `agent-missing`, `unknown-agent`,
`bad-timeout`, `missing-bundle`, `no-review-artifact`, `stale-review-artifact`,
`agent-failed` (whose exit code becomes the process exit code), and
`agent-timeout` (the watchdog kill, with `timed_out: true` in the record).

**What it does not prove.** No real agent or model runs here, so nothing in
this case grades review judgment — calibration does. Freshness is a
modification-time comparison at one-second granularity, so the guarantee is
"not older than the launch", never "written by this agent": an artifact left
behind in the same second as the launch record reads as fresh by design.
`run` never posts: with `--rounds 1` it never records or repairs, and launches again only a reviewer that exited `0` without its file, once (with `--rounds N`, the default 2, it also repeats the launch→check pair, up to N rounds, and still records nothing): the dry-run leg proves the
review is postable, not that anything was submitted. `--timeout` is a kill
budget, not a cost or turn bound, and none of this touches the host.

**Locally.** `make build && ./evals/one.sh run-agent` (needs `bash`, `jq`,
and `git`; seven agent launches, a few seconds). `make evals` runs it with
every other case; the runner fails when `bin/verdict` is missing rather than
grading nothing.
