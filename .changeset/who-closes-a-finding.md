---
"@stainless-code/verdict": patch
---

Only a person or a `verdict verify` receipt closes a finding, and a decision counts for the code it was made on. A `triage[]` claim in `review.json` is a proposal: `report` shows it with the command that settles it, and the finding stays open, with one reviewer as with two. `addressed` counts for the finding's file as reviewed; `false-positive`, `wont-fix`, and `deferred` count for the lines the finding is about, follow them when they move, and end when they change. The code is what the review recorded last did read, not what was fetched since, and a decision stands as long as that code is the same. A decision covers the severity it was made for and anything lower: the same lines reported as something worse open the finding again. A later report with a lower severity no longer opens the gate. A passing gate names what was closed through MCP and what `validation.json` lowered or rejected, and `report` gives the reasons. The same words about two places are two findings, and a decision about one leaves the other open.

The first `record` after the update opens what an older version let the reviewing agent close, and decisions that it can tie to no code. `triage` lists the findings that an ambiguous `--sig` prefix fits.
