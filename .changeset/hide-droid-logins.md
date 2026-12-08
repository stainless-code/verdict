---
"@stainless-code/verdict": patch
---

Review and `verify --sandbox` launches can no longer read other agents' saved logins. Every catalog agent now declares the files it keeps logins and keys in, with the variables that move them, and both sandboxes hide them. The manual lists them under "Agent login files".

What changes for you:

- A reviewing agent still reads its own login. An agent you define in prefs reads none of the listed files, so give it its key through the environment.
- A command under `verify --sandbox` can no longer read the listed files, `~/.env` among them.

The manual also lists which agents' sign-in has been run live inside the review sandbox.
