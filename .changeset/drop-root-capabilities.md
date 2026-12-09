---
"@stainless-code/verdict": minor
---

On Linux, review and `verify --sandbox` launches now hold no capability when verdict runs as root. Before, a root run handed its capabilities to the sandboxed process, which could remount the host writable and unmount what hid your credentials.

**Breaking:** when verdict runs as root, a sandboxed command or agent tool no longer bypasses file permissions: it reads and writes files another user owns only as their modes allow, and it cannot bind a port below 1024. A run as any other user is unchanged. _Migrate:_ have the command listen on a port of 1024 or higher, fix the modes of files it needs, or run verdict as a non-root user.
