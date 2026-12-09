---
"@stainless-code/verdict": patch
---

The split suggestions in a `diff-too-large` refusal no longer name a file your privacy exclusions withhold. They are built from the same exclusion-filtered diff as the cap check and the `--chunk` offer, so a withheld file is neither named in the human output or `--json` nor counted in the byte estimates of "everything but the largest".

When every byte over the cap sits in withheld files, the refusal now says so plainly and offers no `--ignore` advice for a file already excluded: the files still in the diff fit, so the only way under is a smaller range. The range half-split estimate counts only the bytes that would actually be fetched.
