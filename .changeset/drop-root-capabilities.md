---
"@stainless-code/verdict": minor
---

On Linux, review and `verify --sandbox` launches now hold no capability when verdict runs as root. Before, a root run handed its capabilities to the sandboxed process, which could remount the host writable and unmount what hid your credentials. A sandboxed command run as root no longer bypasses file permissions: it reads and writes files another user owns only as their modes allow, and cannot bind a port below 1024.
