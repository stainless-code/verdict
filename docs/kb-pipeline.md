# The KB pipeline: a cited, fact-checked rule pack

How a rule pack earns its claims. It generalizes the method behind the
[Go knowledge base](go-kb/knowledge-base.md), where every card carries Rule,
Why, Enforce, Since, Sources, and Verified. The pack format, the rule-body
sections, and the eval-case files are
[contributing-packs.md](contributing-packs.md)'s; this page adds only the
evidence behind them. `procedure/packs/languages/security` is the worked
example.

## The six steps

1. **Primary sources.** A standard, a weakness catalogue (CWE), the OWASP Cheat
   Sheet Series, or the official documentation or source of the language or
   library. A blog post, a forum answer, and a model's memory are not sources.
2. **Cited atomic claims.** Break each rule's `## When to flag` and
   `## Do NOT flag` into claims that can each be true or false on their own, in
   your own words. Include the version or default that decides one. Open the
   source at the locator you cite. A claim the source does not support is fixed
   or dropped, and the rule text changes with it. A bullet that only sets scope
   ("a test that asserts a 400") states no fact and needs no claim. Check the
   lens body the same way.
3. **Cross-provider fact-check.** A model from another family than the drafter
   judges every claim against its cited source and nothing else: `supported` or
   `unsupported`, with a note. Settle a dispute from the source: where it
   agrees with the checker, fix the claim and the rule, and check the new claim
   again. Record the final verdict.
4. **KB-ID.** The rule id is the KB-ID (`sec-ssrf`). There is no second scheme:
   findings cite it in `kb[]`, and its claims sit under that heading.
5. **A rule plus an eval case that fails without it.** Every rule has a positive
   case whose `expect.json` names it. Removing the rule from `pack.json` then
   fails `pack test`. A case may cover several rules only if each also has a
   case of its own. Keep the pack's negative-trap case.
6. **Publish as a pack.** Bump the pack's `version` (a minor for new or changed
   rules), and add the changeset.

## Records

Records ship inside the pack and are never sent to a model:

```
<pack>/examples/ATTRIBUTION.md  # every source and its terms
<pack>/examples/SOURCES.md      # every claim, one line each
```

They live under `examples/` because the pack layout is closed. The loader
parses nothing there, while vendoring and the tree hash carry it. A rule body
is recalled whole into the review context, so sources do not belong in it. Every
built-in pack is embedded in the binary, so keep a record to one line.

`SOURCES.md` has one `## <rule-id>` section per rule, holding only claim lines:

```markdown
## sec-ssrf

- A paraphrase of one sentence. — `CWE-918` `owasp:Server_Side_Request_Forgery_Prevention#url` — supported
```

The three parts are separated by `—` with a space on each side: the claim, its
sources, and the fact-check result. A source is a backticked URL with its
section anchor, or a short form the file's header expands (`CWE-918`,
`RFC8725#3.1`). A page with no anchor for the passage names it in parentheses
after the source.

A result is `supported`, optionally followed by `: ` and a note. A header line
starting `Fact-check: ` names the checker model, says it is of another family
than the drafter's, and dates the check. A claim added or reworded after the
check reads `supported: drafter only` until the checker has judged it.

## Licences

- **No copied prose.** Rule, lens, and claim text is original wording under the
  repository's MIT licence. Cite by URL, locator, and id; paraphrase, do not
  quote.
- **One attribution file.** `examples/ATTRIBUTION.md` names every source with
  its licence or terms, read from the source's own page, with the date.
- A source whose terms you cannot find, or that forbids reference by link and
  id, stays out.

## Grade it

```bash
make build
bin/verdict pack test --dir procedure/packs/languages/<stack>  # zero skips
bin/verdict pack test <name>                                   # the embedded copy
go test ./internal/packtest/... ./internal/core/pack/...
./evals/one.sh pack-test && ./evals/one.sh pack-check && ./evals/one.sh pack-layers
make schemas-check && make size
```

Prove the cases bite: remove each rule from `pack.json` in turn and watch
`pack test` fail. Add the pack to the sourced list in
`internal/packtest/sources_test.go`, which then requires a claim and an eval
case for each of its rules.

`pack test` runs no model. It proves each rule is present, selected, and cited,
not that a reviewer follows it.
