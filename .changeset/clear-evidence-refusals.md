---
"@stainless-code/verdict": patch
---

A refusal for `coverage[].ranges` values of the wrong type now lists at most 50 problems and says how many it left out, and a missing attestation counts toward the same 50. A two-finder review whose captured execution is incomplete now counts as an evidence error (`execution-incomplete`) and names the missing execution in its refusal and approval reason, where it used to report no evidence errors. The repair loop stops once that gap is the only error left, instead of spending another agent round on it.
