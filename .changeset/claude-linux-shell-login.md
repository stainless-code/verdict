---
"@stainless-code/verdict": patch
---

A Claude Code review run with `--allow-shell` no longer exposes the saved sign-in: the review sandbox hides the login file on Linux and macOS, so the shell cannot read the token or replace it. Set `ANTHROPIC_API_KEY` for those reviews — Claude Code can no longer sign in from the saved login. Linux reviews also stop creating Claude Code's macOS-only state directories.
