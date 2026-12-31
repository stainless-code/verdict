---
"@stainless-code/verdict": patch
---

Reviewers of `verdict run` make fewer slips that cost a second launch. Every reviewer is told to pass file paths relative to its folder, because the long path of the review's copy is easily mistyped. A cross-checker is told to write its results to the file, not into the chat. When a cross-checker had to repair its answer, the prompt named the files by their path in your checkout instead of in its copy; it now names them as the first one does.
