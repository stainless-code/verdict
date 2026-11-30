---
"@stainless-code/verdict": patch
---

Refuse a review launch whose seeded login or configuration file is a symlink, and say so. A relative link inside the agent's state directory (`auth.json -> real.json`, or one that climbs with `..` and stays inside it) was followed and copied into the launch's throwaway home; now any link refuses before anything runs, with the seed's own refusal code `seed-path-unsafe`, a message naming the file and the copy that replaces it, and a seed-specific `try:` hint instead of the binary hint. Absolute links keep refusing too, with the same message and hint.
