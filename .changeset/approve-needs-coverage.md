---
"@stainless-code/verdict": minor
---

**Breaking:** `verdict post --approve` refuses with `coverage-incomplete` when the review does not say that it read every changed line, the same as `verdict gate` does. When the change has no lines to measure, such as a rename, the review says so with `"coverage": []`. `--force` approves anyway, and the posted text and `post.json` name what was open: the missing coverage, the findings that still stand, and open threads the review does not know.
