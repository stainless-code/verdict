---
"@stainless-code/verdict": patch
---

`install.sh`, `install.ps1`, and `setup-verdict` no longer stop on a stale cached archive. When a copy from `VERDICT_ARCHIVE_CACHE` does not match the release's `checksums.txt`, the installer says so, deletes it, downloads the archive again, and verifies that. A download that does not match still installs nothing.
