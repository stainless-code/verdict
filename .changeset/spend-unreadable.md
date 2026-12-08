---
"@stainless-code/verdict": minor
---

A spend receipt that exists but cannot be counted is no longer read as $0. Before, a consented `fetch` over a `budget.json` it could not read or parse started a new ledger over the recorded spend, and the monthly ceiling, `loop --max-cost-usd`, and `report --cost` left unreadable receipts out of the total. Now only a missing file means no spend. The new `spend-unreadable` refusal names each file, what is wrong with it, and what to do.

**Breaking:**

- A `budget.json`, `cost.json`, or chunk cost record that is a symlink, is not a regular file, cannot be read, is larger than 8 MiB, or is not a JSON record (`budget.json` must be an array of objects) now refuses `spend-unreadable`. This applies to the bundle's own ledger on a consented `fetch`, `run`, or `loop`, and, under a monthly ceiling, to every bundle under `.verdict/state/`. `--consent-over-budget` does not lift it.
- A symlinked `.verdict`, `.verdict/state`, or bundle directory, dangling or not, or a state directory that cannot be listed, refuses the same way instead of totalling $0.
- No write, lock, or removal passes a linked directory: from `.verdict` down, a symlink or junction on the way refuses, even one that points inside the repository. A path with `..` after `.verdict` refuses as well. `triage` and `drain post` now refuse a linked bundle like the other writing verbs, and the journal warns instead of writing through a linked directory of its own.
- `fetch` and `fetch-local` now refuse `record-failed` when a consented run's receipt cannot be written, instead of warning and continuing.
- `fetch` and `fetch-local` given `--consent-over-budget` now check the ledger before writing anything into the bundle, and refuse an unreadable or full one even when the run turns out to need no receipt.
- `loop --max-cost-usd` no longer reports a passing round as passed when that round's receipt cannot be read.
- Every `.lock` file verdict takes must now be a plain file with one name. A symlink, a dangling link, a hard-linked file, or a non-regular file is refused, so nothing is created or written through it.
- A personal `settings.json`, or its directory, that is a link to nothing now refuses `bad-config` instead of reading as no spend ceiling.
