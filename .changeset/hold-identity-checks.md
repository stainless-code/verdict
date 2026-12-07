---
"@stainless-code/verdict": patch
---

A file or directory removed and made again while verdict is checking it is now refused. Linux filesystems such as ext4 give a removed file's inode number to the next one created, so the new one could pass as the one verdict had checked: in a review's snapshot and the files copied back from it, in `verify.share` and the git directories `verify --sandbox` protects, in retained reproductions and the query cache directory, and in reads that refuse symbolic links. verdict now holds the original open until the comparison.

On Linux, a sandboxed launch also refuses, with nothing run, when a path it binds cannot be held open while `bubblewrap` mounts it (for example at the open-file limit), instead of going on with a weaker check. It likewise refuses when it cannot read a directory inside a credential store that you can write through a group or an ACL, not only one you own.
