---
"@stainless-code/verdict": minor
---

A group-writable directory could pass as private when the group had members that `/etc/group` and `/etc/passwd` did not list, as a macOS or network directory service adds. verdict now asks the system for a group's members, and counts the group as shared unless it can list all of them. This covers identity probes, unsandboxed launches, and extension programs and their run directories.

**Breaking:** these now refuse where some passed before. On macOS no group counts as private, whatever your account. On Linux a group counts as private only when `/usr/bin/getent` runs and the `passwd`, `group` and any `initgroups` line of `/etc/nsswitch.conf` name `files`, `altfiles` or `systemd` alone, each appears once, `initgroups` names no source that `group` does not, no action such as `[NOTFOUND=return]` can stop the walk early, and verdict can read every store those sources hold, so a host that names a directory source such as `sss` or `ldap`, as some distributions do by default, treats every group-writable directory as shared. To clear a refusal, run `chmod g-w` on the directory the message names.
