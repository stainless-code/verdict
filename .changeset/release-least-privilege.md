---
"@stainless-code/verdict": patch
---

The job that signs and publishes a release no longer installs a TypeScript compiler or builds the bundled `./client`. The client is compiled in a job with a read-only token, and the release accepts only the files its sources compile to.
