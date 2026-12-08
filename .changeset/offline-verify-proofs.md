---
"@stainless-code/verdict": minor
---

`verify` now keeps a proof you can check again later. Every run is added to the bundle's `verify-history.json` (the newest 20 per check), and the receipts record the posture the command ran under: sandbox mechanism, environment allowances and shared directories.

`verify <owner/repo> <pr> --rerun` replays the recorded commands offline and reports `fresh-pass`, `fail` or `stale`. A command runs only on the content its record tested; moved content reads `stale`, and nothing runs. A re-run never gets a broader posture than the recorded run (`posture-broader`). A `VERIFIED` claim on moved content is now called `stale`, and `report` marks `data.patch.verifyStatus`.

An older `verdict` cannot read a receipt that records a sandbox or an environment allowance, and applies no claim from it: record with the version that ran `verify`.
