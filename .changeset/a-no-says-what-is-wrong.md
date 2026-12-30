---
"@stainless-code/verdict": patch
---

A no now says what is wrong. `record`, `gate`, `report`, `next` and `ready` print each open finding with how bad it is, the place, and its first sentence, and how to close or dismiss one. `next` names `verdict fix`, which also works for a local review, and `report` speaks of threads only after a review was posted. The exit codes stay as they were. The worst findings come first.

Text from a change or a review cannot give commands to a CI runner. GitHub Actions and Azure Pipelines read `##[` and `##vso[` as a command anywhere in a line, so Verdict prints a space before the bracket, and `--json` writes it as `\u005b`. `verdict fix` and `verdict show` leave it alone outside of CI, because `${x##[0-9]}` is plain bash.
