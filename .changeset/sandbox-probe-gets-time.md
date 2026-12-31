---
"@stainless-code/verdict": patch
---

On Linux, the first test of the sandbox gets more time where the sandbox needs many mounts. A review needs that many in a checkout with more than a thousand secret files, for example. The test had 15 seconds whatever it had to build, and on a slow or loaded machine the review, or `verify --sandbox`, could refuse with `did not finish its probe within 15s`. bubblewrap before 0.13, such as the one of Ubuntu, takes longer for every further mount.
