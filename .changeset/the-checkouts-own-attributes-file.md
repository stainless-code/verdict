---
"@stainless-code/verdict": patch
---

The copies that `verdict run` and `verdict verify` make know a relative `core.attributesFile` that nobody tracks.

Git looks for such a file from the top of its working tree, and for a copy that was the copy, which doesn't have it. So files kept their line endings where the checkout's attributes convert them, and a receipt could name another tree than before. Now git gets the full path of the file in your checkout.
