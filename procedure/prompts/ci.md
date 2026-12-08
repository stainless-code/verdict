# CI REPORT — review without posting

Read-only loop for pipelines: full judgment, zero writes to the code host. A report-only
review passes the same quote, receipt, spec and coverage checks as a posted one, because
`record` runs them before anything is rendered.

1. Task list first. Fetch: `verdict fetch owner/repo N`. Add `--since <ref>` only to limit
   the review to commits after a ref you already reviewed; a first review has none.
2. Review exactly like `prompts/review.md` steps 2–6, then write `.verdict/state/N/review.json`
   and `cost.json` as its steps 7 and 8 say — same shape, coverage attestation and receipts.
   Skip its nudge and its `post`: name any `ready` blockers in your summary instead.
3. Check it: `verdict record owner/repo N --dry-run`. Fix every problem it lists, at most
   3 rounds; if problems remain, STOP and report them instead of recording a partial review.
4. Store it: `verdict record owner/repo N`. This writes the local stores; nothing is posted.
5. Render it: `verdict report owner/repo N --output .verdict/state/N/report.md`.
   Never call `post`.
6. Summary to stdout: counts per severity + report path. Done when the report file exists.
