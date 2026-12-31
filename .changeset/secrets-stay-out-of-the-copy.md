---
"@stainless-code/verdict": patch
---

`run` no longer gives the agent the files that verdict withholds as secrets.

Verdict keeps files such as `.env`, `id_rsa`, `server.pem`, `credentials.json`, `.npmrc`, and `*.tfstate` out of the diff that is reviewed. But the agent works in a copy of your repository, and there it could still read them:

- `full.raw.diff` had the changes to such a file, and so had `incremental.diff` in a review of new commits, and `inline.json` when somebody had commented on the file.
- Committed files of these names were in the copy as files. Only `.env` and `.env.*`, `.envrc`, `.npmrc`, and other settings files were left out.

An agent that reads one of them sends it to its model. This has been so since 0.8.0, the first version with such a copy. Before that, an agent worked in your checkout itself.

Now none of it is in the copy, under either name of a renamed file, and also when an older version fetched the change. `run` names the files that it left out, and tells the agent not to report them as missing. A file that your ignore rules exclude is still in the copy: it is context, not a secret. The review folder in your checkout keeps `full.raw.diff`, because verdict recognizes the change by it.

**What to do:** if a change that you had reviewed contained a real key, or the repository tracks one, change that key.
