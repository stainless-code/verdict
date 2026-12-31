---
"@stainless-code/verdict": patch
---

`verdict run` starts its agents sooner in big repositories.

Before the first agent starts, `run` copies the tracked files of your checkout, so that no agent works in the checkout itself. Until now it read every file several times and let git store and name the whole copy, which only `verify` needs. It now reads each file once, several at a time on Linux and macOS. A whole `run` with one reviewer that answers at once, on the TypeScript repository (70,190 files, 431 MB), measured on the machines of GitHub Actions, the middle one of three runs:

|         | before     | now        |
| ------- | ---------- | ---------- |
| Linux   | 15.6 s     | 9.8 s      |
| macOS   | 2 min 31 s | 1 min 27 s |
| Windows | 3 min 10 s | 2 min 43 s |

The times vary from run to run: on macOS from 1 min 14 s to 1 min 34 s now, and one run on Windows took as long as before. How much you gain depends on your disk and on the number of files.

The agents see the same files as before, byte for byte. Files that no agent may see, such as secrets and agent configuration, are no longer opened at all; before, they were copied first and then removed. If a folder of the repository has been replaced by a symbolic link and a tracked file is found behind it, `run` still refuses, and now says which file it is and what to do. A file that is replaced by a link while it is being copied is refused as well, or copied as it was before; its new content never gets into the copy.

`run` no longer leaves a commit and a tree in `.git` for each review. A file that you change while the copy is made is in it as `run` finds it when it gets there, and one that you delete before that is missing, as before.
