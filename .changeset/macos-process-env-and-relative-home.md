---
"@stainless-code/verdict": patch
---

**Security:** a `HOME` that is unset or relative no longer names a settings file in the directory `verdict` runs in, so a reviewed repository's own `.config/verdict/settings.json` can't be read as yours. The programs `verdict` starts (`gh`, `git`, agents, verify commands) now get your account's home directory when `HOME` is unset or relative, so none of them reads a repository's own `.config` as yours; relative XDG base directories are no longer passed to them. On macOS, review launches and process extensions now warn, as `verify --sandbox` already did, when your environment holds secrets: the sandbox can't stop a launch reading other processes' environments, and the manual says what to do about it.

**Breaking:**

- With a relative or unset `HOME` (and no absolute `XDG_CONFIG_HOME`), `verdict` reads no personal settings, spend limits and privacy exclusions included, warns, and keeps nothing under it. On Windows an unset `HOME` now means `USERPROFILE`. _Migrate:_ set `HOME` to an absolute path.
- A relative `XDG_CONFIG_HOME` is now ignored, as the XDG specification says, and `verdict` reads `~/.config` instead. _Migrate:_ make it an absolute path.
- When `HOME` is unset or relative and the user database names no home directory for your account, `verdict` starts no program and says to set `HOME`. On Windows, an unset `HOME` with an absolute `USERPROFILE` is not refused.
