---
"@stainless-code/verdict": minor
---

The `verdict/` pack namespace is now reserved for the packs verdict ships.

**Breaking:** an org or repo pack named `verdict/<slug>` is refused `bad-pack` by review, `pack list`, `pack check`, `pack test`, `pack add` and `pack sync`, and a `verdict.lock` row cannot name one. _Migrate:_ rename the pack in its `pack.json` into your own namespace, such as `acme/go`. A pack you vendored under a `verdict/` name earlier also needs its `verdict.lock` entry and its `.verdict/packs/<slug>/` tree deleted before you add or sync it again.
