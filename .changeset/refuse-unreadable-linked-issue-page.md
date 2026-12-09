---
"@stainless-code/verdict": patch
---

`fetch` on GitHub no longer reads a linked-issue answer that carries no issue list, or does not say whether it was the last page, as a pull request that links nothing. It warns `issue-unavailable (host-error)` and goes on, as it does for any other linked-issue read it cannot trust, so a keyword-named issue is read through the issue API instead of being quietly missing. An answer that says more issues follow without naming where they start is refused the same way. The class is carried by the refusal itself, never read from the page's text, so a title like "Fix 404 page" cannot make it a `not-found`.
