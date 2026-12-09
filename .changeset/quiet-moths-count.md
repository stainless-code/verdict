---
"@stainless-code/verdict": patch
---

`calibrate` now finds the comments `post` published on GitHub and GitLab, so posted findings no longer all read `unknown`. Review thread counts on Forgejo, Azure DevOps and GitLab no longer treat an open or unreadable thread as resolved.

Behaviour changes to check before upgrading:

- `calibrate` settles only comments posted by the account it runs as. Run it with the same account that ran `post`.
- On Azure DevOps, `fetch` and `threads` refuse an `AZURE_DEVOPS_ORG` that is not `dev.azure.com` or `{org}.visualstudio.com`, and a repository not written as `project/repository`.
- Threads that used to read resolved can now read open, so `ready` and an approving `post` may block where they passed before: an Azure DevOps thread with no or unknown status, and a GitLab discussion with no resolved flag.
- On Forgejo, several comments from one review on one line are now one thread.
