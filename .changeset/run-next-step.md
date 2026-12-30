---
"@stainless-code/verdict": patch
---

After the review of a pull request, `verdict run` names `record` and then `report` as the next step, and `post` apart from them, for publishing. It named `post` alone, so somebody who only wanted a report could publish one. `run` also prints the next step without `--json`.
