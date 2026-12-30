---
"@stainless-code/verdict": patch
---

A no now says what is wrong. `record`, `gate`, `report`, `next` and `ready` print each open finding with how bad it is, the place, and its first sentence, and how to close or dismiss one. `next` names `verdict fix`, which also works for a local review, and `report` speaks of threads only after a review was posted. The exit codes stay as they were. The worst findings come first.

Text from a change or a review cannot give commands to a CI runner: Verdict prints a space after the hashes of `##[` and `##vso[`, which GitHub Actions and Azure Pipelines read as a command anywhere in a line.
