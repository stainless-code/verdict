---
"@stainless-code/verdict": patch
---

A store lock is now released the moment its writer finishes. Before, a child process being started in the same instant kept a copy of the lock's file open until it began running, so a waiting writer could find the lock still taken after its holder was gone: delayed for a few milliseconds, and refused as `store lock busy` if that start stalled past the five-second wait.
