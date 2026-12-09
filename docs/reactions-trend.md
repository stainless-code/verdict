# `calibrate --reactions` and `trend --rules`

Use `calibrate OWNER/REPO PR --reactions --json` to inspect helpful signals on
posted review comments. It reads GitHub reactions, GitLab award emoji on
discussion notes, Forgejo reactions, or Azure thread likes. GitLab counts only
`thumbsup` and `thumbsdown`. Add `--reaction-reason TEXT` only after a human
supplies a reason for a false-positive proposal. Review `data.proposals` — a
vote is evidence, never an instruction. Submit accepted `claim` objects through
the existing review triage claims or `triage` with the same rationale. No finding
or KB counter changes during the reaction read.

Use `trend OWNER/REPO --rules --json` for sorted per-rule finding outcomes.
`accepted` counts addressed findings; `false_hits` counts false-positive findings.
Both rates divide by `judged`, their sum — zero judged produces null rates.
Other finding statuses count toward `cited` only. Duplicate citations in a finding
count once.

GitHub and Forgejo exclude `user.type == "Bot"`, logins ending in `[bot]` (case
insensitive), and the account that authored the posted review comment. GitLab
uses user IDs and its `bot` field to exclude bot, self, and merge-request-author
reactions. Azure excludes a comment's own poster from its likes and has no bot
marker. PR-author reactions remain eligible outside GitLab. Bot classification
takes precedence over self classification where both apply. `excluded.bot`,
`excluded.self`, and `excluded.author` report dropped counts. Every proposal
records `reactor` (the login) and `role`: `pr-author`, `reviewer` for a known
review-comment author, or `other`. Roles describe the available evidence — they
do not grant approval. Identity reads are paginated; failed reads refuse instead
of falling back to totals.

`--reaction-reason` applies the same rationale to **every eligible 👎 proposal**
in that run. Check each claim before submitting it. Matching uses the posted
review ID, the sig parsed from the comment's final finding marker, and its path.
Markerless comments, foreign review IDs, and other unmatched comments are
counted in `unmatched`; comment prose is not used as identity.
