---
"@stainless-code/verdict": patch
---

Fixed: crafted backticks in a finding's text could get a Markdown link, image or HTML through the escaping that review comments and reports use. Backtick runs that open no code span are now written escaped, so two fields on one line cannot pair backticks across each other, and the spec sources in the checklist summary keep no raw markup.
