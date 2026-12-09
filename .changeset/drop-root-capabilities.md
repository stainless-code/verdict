---
"@stainless-code/verdict": minor
---

On Linux, review and `verify --sandbox` launches now hold no capability when verdict runs as root. Before, a root run handed its capabilities to the sandboxed process, which could remount the host writable and unmount what hid your credentials.

**Breaking:** when verdict runs as root, a sandboxed command or agent tool no longer bypasses file permissions: it reads and writes files another user owns only as their modes allow, and it cannot bind a port below 1024. A run as any other user is unchanged. _Migrate:_ have the command listen on a port of 1024 or higher, since running verdict as another user does not restore the right to bind a lower one, and give the command a file's owner or group rights to it rather than relying on root to read or write it.
