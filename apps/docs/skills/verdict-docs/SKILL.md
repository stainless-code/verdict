---
name: verdict-docs
description: "Read the Verdict documentation instead of answering from memory: commands and their options, settings, error codes, which agents and code hosts work, the JSON output, the schemas. Use when a question is about Verdict itself. To run a review, load the `verdict` skill instead."
---

# Verdict docs

The documentation is at https://stainless-code.com/verdict. Read the page before you
answer: it changes with each release.

To review a change, load the skill `verdict`. The user gets it with
`verdict skill install`.

## Find the page

1. Fetch https://stainless-code.com/verdict/llms.txt. It has one line for every page.
2. Fetch the page as Markdown: its address with `.md` at the end.

You can skip the first step for these:

| Question                                                          | Page                                                                           |
| ----------------------------------------------------------------- | ------------------------------------------------------------------------------ |
| Options and exit codes of a command                               | `/reference/commands/<name>.md`, for `verdict index` it is `code-index.md`     |
| An error with a code such as `agent-has-shell`                    | `/reference/errors.md`, one heading for each code. It is long, so search in it |
| A key in `.verdict/config.json` or `settings.json`, or a variable | `/reference/settings.md`                                                       |
| Why the gate says no                                              | `/rules.md`                                                                    |
| Does it work with this agent, or on this host?                    | `/agents.md`, `/hosts.md`                                                      |
| Something doesn’t work                                            | `/help.md`                                                                     |
| JSON output, TypeScript, Go, other languages                      | `/build.md`                                                                    |
| What an update breaks                                             | `/reference/updating.md`                                                       |

https://stainless-code.com/verdict/llms-full.txt has almost all pages in one file. The
list of errors isn’t in it.

## What the examples assume

They play in a small shop, `acme/shop`, with pull request 12 and a review of local changes
that is called `local-work`. Replace these with the names of the user. The pages describe
the released version. Compare it with `verdict --version`.
