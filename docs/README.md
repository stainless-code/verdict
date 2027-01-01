# docs/ — the long-form pages

One line per page. The [site](https://stainless-code.com/verdict) is written for
people who use Verdict, and lives in `apps/docs`. These pages are for people who
work on it, and hold the whole contract.

## A part of the site is made from these

`bun run write:reference` in `apps/docs` writes them into the site, and
`check:reference` fails when the two differ.

- [Refusal codes](troubleshooting.md): every refusal code the binary can emit, with its cause and its fix, kept in sync with the registry by the archtest guard. The site has the same codes in words for somebody who has just seen one (`reference/errors.mdx`, written by hand), and the check fails when a code is missing there.
- [Manual](manual.md): the operator contract: the --json envelope, exit codes, store files, refusal codes, control files, model wiring, and every provider. The site compares its defaults with the table in it.

## Only here

- [Extensions](extensions.md): the protocol for the external programs you allow Verdict to run: how to list one, what it can reach, and what it reads and prints.
- [Adding a verb](adding-a-verb.md): the five surfaces one command reaches, and the two allowlists that decide where it may stop.
- [ADR: forge-native linked issues](adr-forge-native-issues.md): why the core reads linked issues only through the forges it already talks to, and how an external tracker's text arrives through `--spec`.
- [Benchmark corpus](benchmark.md): how the measured review rates are built and graded offline, and what the comparison page may cite.
- [CI and test rules](ci-and-tests.md): the skip-token ban on commit messages, and the rules that keep the suite deterministic.
- [CI recipe](ci-recipe.md): the copy-paste workflow that runs fetch, review, gate and post on your own runner.
- [Contributing packs](contributing-packs.md): language packs, offline eval fixtures, and host adapters, with the verification checklist for each.
- [Sandbox limits](sandbox-limits.md): the short page Verdict's own sandbox messages link to. GitHub does not show the manual, which is too large.
- [Typed configuration](config.md): strict parsing, cascading defaults, scoped plans, captured provenance, and configuration explain/preview.
- [Exclusions and withholding](exclusions.md): trusted ignore patterns, byte receipts, finding suppression, severity floors, and quiet reports.
- [Glossary](glossary.md): the vocabulary the help, prompts and reports use, grouped by where you meet it.
- [Go KB index](go-kb/README.md): what the knowledge base is, and where the `go-*` skills embed a copy of it.
- [KB pipeline](kb-pipeline.md): how a rule pack's claims get primary sources, a cross-provider fact-check, and an eval case per rule.
- [Go knowledge base](go-kb/knowledge-base.md): the 131 cards the `go-*` skills are built from: Rule, Why, Enforce, Since, Sources.
- [Go rules](go-rules.md): the adopted rules, one per line with their `GO-<TOPIC>-<NN>` IDs and enforcement markers.
- [Claims](landing-claims.md): the factual claims of the README and the site, and what checks each one.
- [OpenSSF Best Practices audit](openssf-best-practices.md): the Passing-level criteria audited against this repository, what is met, and what is outstanding.
- [Policy contract](policy-contract.md): requirement gates, evidence, consent, privacy constraints, and publication outcomes.
- [Reactions and rule trends](reactions-trend.md): `calibrate --reactions` proposals from votes on posted comments, and `trend --rules` per-rule acceptance and false-hit rates.
- [Vision](vision.md): what Verdict is, what it refuses to be, and where its craft comes from.
