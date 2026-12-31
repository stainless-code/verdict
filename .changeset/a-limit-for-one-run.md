---
"@stainless-code/verdict": minor
---

`verdict run --max-cost-usd <usd>` starts no further launch for a review that has cost that much. Before each further launch it adds up what the launches so far have cost, and starts none once that reaches the limit, or when less is left than a quarter of what they cost on average. The first launch always starts, since nothing says yet what it costs. So a run can cost more than the limit: inside a launch only `claude` stops, after the answer that crosses the amount, and the other agents finish it, however much it costs. A review that finishes over the limit counts, with a warning, and one that the limit stops is not posted. Two reviewers start with half each. When the limit ends a run, it refuses `run-cost-limit` and says what the run cost, what is missing and how to go on. With two finders a finished reviewer is kept, and `--resume` starts only the rest. A run that ends well says at its end what it cost beside the limit, or that the agent reported no cost, so that the limit could not be checked. There is no limit unless you pass one. The Action takes it as `max-cost-usd`.

A monthly limit in verdict cannot hold in CI, because each job starts without the costs of the others. `run` now warns when it meets such a limit there. The CI files from `init --ci` and its `next:` line say what does hold: a spend limit on the key, at your provider. The docs link to those pages.

A review also counts as unfinished when `claude` exits 0 but reports in its result that it broke off. It counted as finished before. Verdict sees this only in the result it asks for itself; with your own `--output-format` after `--` it is not seen, and `run` warns about that at the launch.

When both reviewers of the first run failed, `gate` names that run and the way on, instead of only the missing `findings.json`. The hint for a missing review no longer offers to write it by hand where two reviewers were asked for, and `run --print --rounds 3` shows a command that works.

`verdict uninstall` no longer says to delete the file where the installer put it there and `VERDICT_INSTALL_METHOD` says otherwise: it names the way that also removes the receipt, and with `--remove-path` the PATH line.
