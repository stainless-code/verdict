---
"@stainless-code/verdict": patch
---

Fixed: text from a finding could render as live Markdown or HTML in some published places. A review body split at the host's size limit could cut a code span and leave the rest unescaped, and inline comments, drain replies, the summary comment, `report --output`, `handoff` and extension evidence wrote some stored values without escaping them. Every split part now reads on its own, and every stored value is written as text. A stored line that starts with `/` is now escaped, so GitLab does not run it as a quick action.

Visible changes: inline comments and drain replies keep their paragraphs, lists and code but escape HTML, links and tables; `handoff` puts the brief in a `text` fence and the verify command in a code span; `calibrate` reports `comment not found live` for an inline comment an earlier version posted with different bytes.
