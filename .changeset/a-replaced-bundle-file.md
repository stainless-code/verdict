---
"@stainless-code/verdict": patch
---

`verdict run` with two reviewers no longer refuses to start one because a file of the bundle was replaced while it was copied for it.

Verdict replaces such files itself, for the other reviewer. Now it looks at the file again, up to three times in all, with the same checks each time, and copies the newer one. Anything but a regular file in its place is refused at once.
