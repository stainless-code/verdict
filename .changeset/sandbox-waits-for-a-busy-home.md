---
"@stainless-code/verdict": patch
---

On Linux, verdict no longer gives up on its sandbox after three quick tries when other programs create or delete folders in your home or `~/.cache` meanwhile.

It tries again for about ten seconds now, with a longer pause each time. Before, a busy computer could use up all three tries within a second, and nothing ran. It still starts your command, or the agent, only once.
