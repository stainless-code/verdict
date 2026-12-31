---
"@stainless-code/verdict": patch
---

A local review says when it leaves out rules you have. It reads `.verdict/kb.jsonl` from the commit the change starts at, so a rule committed later, or not committed yet, did not apply, and nothing said so. `fetch-local` now warns with the number and the names of those rules, and says from when on they apply. A finding that cites such a rule no longer gets "unknown kb rule … (no .verdict/kb.jsonl yet)" when the file is there.

It says the same of `.verdict/config.json`: when the one in your checkout is not the one the review uses, for example because you added a spend limit and did not commit it, `fetch-local` warns. Such a limit was ignored without a word.
