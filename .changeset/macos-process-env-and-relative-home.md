---
"@stainless-code/verdict": patch
---

**Security:** a `HOME` that is unset or relative no longer names a settings file in the directory `verdict` runs in, so a reviewed repository's own `.config/verdict/settings.json` can't be read as yours. Behaviour change: with a relative `HOME`, `verdict` reads no personal settings (spend limits and privacy exclusions included) and warns, and it keeps nothing under it; on Windows an unset `HOME` now means `USERPROFILE`. On macOS, review launches and process extensions now warn, as `verify --sandbox` already did, when your environment holds secrets: the sandbox can't stop a launch reading other processes' environments, and the manual says what to do about it.
