# Verdict

Code review in your editor, with your own [verdict](https://stainless-code.com/verdict)
binary and your own coding agent: run a review, read the findings where they are,
triage them, check merge readiness and ship.

The extension is a window onto verdict. Findings, severity order, readiness and
cost all come from verdict's own output; the extension decides none of them.

## What you get

- **Diagnostics, hover cards and quick fixes** from `verdict lsp`: accept a
  finding, dismiss it as a false positive, or verify it in verdict's sandbox.
- **Findings view**: bundle, file, finding, filtered by severity and by open or
  triaged. Click to jump.
- **Run a review** of staged changes, a branch or a pull request. You see
  verdict's cost estimate and confirm before anything is spent; progress streams
  into a notification you can cancel. For a pull request you can then post the
  review, after a dry run and a second confirmation.
- **Status bar**: what `verdict gate` (and `verdict ready` for a pull request)
  answers, and this month's spend against your budget. Click for the breakdown.
- **Review threads**: open threads of your pull request bundles, jump to the
  code, resolve the ones verdict wrote.
- **Fix patches**: "Preview Fix Patch" on a bundle shows what `verdict fix`
  wrote in the diff view; apply it or discard it. A patch your files already hold
  is shown, with nothing to apply. If only some files can take it, you get a
  warning and no preview. Applied files are left unsaved for you to review.
- **Knowledge base**: "Promote to Knowledge Base…" on an accepted finding asks
  for the rule in your words and its scope.
- **Lens packs**: an open `pack.json` is checked against verdict's schema, and
  "Test Lens Pack" shows failing eval cases in the Problems panel.
- **Dashboard**: `verdict serve` inside the editor.
- **Verdict: Doctor** shows what `verdict doctor` finds.

## Setup

The extension runs in VS Code and in editors built on it, such as Cursor,
Windsurf and VSCodium. Those editors install it from Open VSX as
`stainless-code.verdict-vscode`. In VS Code, download `verdict-<version>.vsix`
from the [GitHub release](https://github.com/stainless-code/verdict/releases/latest)
and run **Extensions: Install from VSIX…**.

Install verdict, then open a folder inside a git checkout:

```sh
npm i -g @stainless-code/verdict
```

The extension never downloads anything. It looks for the binary in this order:

1. the `verdict.path` setting (an absolute path);
2. the `VERDICT_BIN` environment variable;
3. a global npm install's platform package;
4. `verdict` on `PATH`.

The third and fourth never take a binary from inside a workspace folder, and
relative `PATH` entries are skipped. A copy installed in your project's
`node_modules` is used only if you turn on `verdict.useWorkspaceInstall`, and
only in a trusted workspace.

Every setting is machine-scoped: a repository's `.vscode/settings.json` cannot
choose the binary, the agent or a flag.

## Running a review

Set `verdict.review.agent` or name the agent when asked. Reviews run with
verdict's defaults: the agent gets no shell and runs in verdict's sandbox. The
`verdict.review.allow*` settings pass the matching opt-in flags to `verdict run`;
each setting says what it gives up, and the confirmation lists the ones in force.

Canceling sends what Ctrl-C sends, and verdict stops the agent. Windows has no
such signal for a child process, so there canceling ends verdict and every
process it started with `taskkill /T /F`.

## Restricted Mode

In an untrusted workspace the extension is read-only:

- `verdict lsp` and `verdict serve` start with `--read-only`;
- nothing runs a review, verifies, triages, applies a patch, promotes, resolves
  a thread or posts;
- `verdict ready`, which asks the pull request host, is not run;
- a binary inside the workspace is never used, however it is named.

Findings, threads, the gate, spend, the patch preview, pack tests, the dashboard
and Doctor stay available.
Set `verdict.readOnly` for the same read-only behavior in a trusted workspace.

## Privacy

The extension sends no telemetry, opens no network connection of its own, and
reads or stores no credential. It runs your `verdict` binary, which talks to your
pull request host and your agent exactly as it does in a terminal. The dashboard
frames the loopback address `verdict serve` prints; its session token stays in
that frame, and the server stops when you close the panel.

## Remote windows

In an SSH, container or WSL window the extension runs on the remote side, next
to your code: install verdict there. Remote windows are not tested. The
dashboard also needs the server's port forwarded under the same number.
