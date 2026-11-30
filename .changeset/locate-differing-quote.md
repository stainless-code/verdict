---
"@stainless-code/verdict": patch
---

A `text-differs` finding quote problem now says where the quote is: `quote matches <path>:<N>, cited <line>` when the text sits on another line of the diff's hunks on the cited side, or `quote matches no line in <path>`. The quote stays unverified.
