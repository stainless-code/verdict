---
"@stainless-code/verdict": patch
---

The copy in which `verdict verify` runs your command holds only what it opened and checked in your checkout.

`verify` now makes its copy the way `run` does: it opens each tracked file once, checks that no link has taken its place or that of a folder above it, and lets git work on the copy only. A file that is replaced by a link while the copy is made is refused, or in the copy as it was before. What the copy holds and the tree that a receipt names stay the same.
